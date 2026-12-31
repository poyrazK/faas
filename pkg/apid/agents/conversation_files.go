package agents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// Files in a conversation (ADR-20261224213000 amendment 6): a user's are
// uploaded one by one and then named in a message; the agent's are the output
// files of its reply's run. Both are read by message and name.

// ConversationFileStore records uploads and changes budgets;
// *agentstore.Store implements it.
type ConversationFileStore interface {
	ReserveConversationFile(ctx context.Context, accountID, conversationID string, f agentstore.NewConversationFile) (id, key string, err error)
	CompleteConversationFile(ctx context.Context, id, sha256 string) error
	ForgetConversationFile(ctx context.Context, id string) error
	UpdateConversation(ctx context.Context, accountID, id string, u agentstore.ConversationUpdate) (agentstore.Conversation, error)
}

const (
	fileUploadTimeout  = api.ExecutionFileUploadTimeout // runfiles.BudgetedHandler allows no longer
	fileAbandonTimeout = 5 * time.Second
)

func filesRefused(status int, detail string) *api.Problem {
	return api.NewProblem(status, api.CodeAgentFilesInvalid, "Files not accepted", detail)
}

func (h *Handler) filesOff(acct state.Account) *api.Problem {
	if prob := h.conversationsOff(acct); prob != nil {
		return prob
	}
	if h.ConversationFiles == nil || h.ConversationFilesEnabled == nil || !h.ConversationFilesEnabled(acct) {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentConversationsUnavailable, "Files are not available yet",
			"files in conversations are not switched on for this account")
	}
	if h.Files == nil {
		return api.ErrCapacity("files are unavailable on this control-plane host")
	}
	return nil
}

// UploadConversationFile handles POST
// /v1/agent-conversations/{id}/files?name=, whose body is the file.
func (h *Handler) UploadConversationFile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.uploadConversationFile(w, r, acct, r.PathValue("id"), false, func(err error) *api.Problem {
		return h.problem(acct, "agent_conversation.upload", err)
	})
}

// ChatUpload handles POST /v1/agent-chat/files?name=.
func (h *Handler) ChatUpload(w http.ResponseWriter, r *http.Request, acct state.Account, t agentstore.ConversationToken) {
	if prob := chatFilesOff(t); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	fail := func(err error) *api.Problem { return h.chatProblem(w, acct, err) }
	if t.MessagesLeft < 1 {
		api.WriteProblem(w, fail(agentstore.ErrTokenSpent)) // nothing could send the file
		return
	}
	h.uploadConversationFile(w, r, acct, t.ConversationID, true, fail)
}

func chatFilesOff(t agentstore.ConversationToken) *api.Problem {
	if t.Files {
		return nil
	}
	return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Files not allowed", "this conversation token does not send or read files")
}

func (h *Handler) uploadConversationFile(w http.ResponseWriter, r *http.Request, acct state.Account, conversationID string, browser bool, problem func(error) *api.Problem) {
	name, size := r.URL.Query().Get("name"), r.ContentLength
	if prob := firstProblem(h.filesOff(acct), uploadProblem(name, size)); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), fileUploadTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(deadline)
	_ = controller.SetWriteDeadline(deadline.Add(fileAbandonTimeout))
	id, key, err := h.ConversationFiles.ReserveConversationFile(ctx, acct.ID, conversationID, agentstore.NewConversationFile{Name: name, Bytes: size, Browser: browser,
		AccountBytes: api.AgentConversationFileBytesPerAccount[acct.Plan.PlanIndex()]})
	if err != nil {
		api.WriteProblem(w, problem(err))
		return
	}
	if err := h.storeConversationFile(ctx, id, key, r.Body, size); err != nil {
		h.abandonConversationFile(ctx, id, key)
		var broken *uploadBrokenError
		if errors.As(err, &broken) {
			api.WriteProblem(w, api.ErrValidation("the upload ended before the whole file had arrived"))
			return
		}
		h.Log.Warn("agents: store conversation file", "conversation_id", conversationID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("the file could not be stored; try again"))
		return
	}
	httpkit.WriteJSON(w, http.StatusCreated, api.AgentConversationUpload{ID: id, Name: name, Size: size})
}

func uploadProblem(name string, size int64) *api.Problem {
	switch {
	case !agentrunproto.PlainFileName(name, api.AgentConversationFileNameMaxBytes):
		return filesRefused(http.StatusUnprocessableEntity, fmt.Sprintf(
			"name must be a plain file name of at most %d bytes, without folders and not starting with a dot", api.AgentConversationFileNameMaxBytes))
	case size < 0:
		return filesRefused(http.StatusLengthRequired, "send the file as the request body, with its Content-Length")
	case size == 0:
		return filesRefused(http.StatusUnprocessableEntity, "the file is empty")
	case size > api.AgentConversationTurnFileBytesMax:
		return filesRefused(http.StatusRequestEntityTooLarge, fmt.Sprintf("a file may hold at most %d MiB", api.AgentConversationTurnFileBytesMax>>20))
	}
	return nil
}

// uploadBrokenError is a request body that ended early.
type uploadBrokenError struct{ err error }

func (e *uploadBrokenError) Error() string { return "read the upload: " + e.err.Error() }
func (e *uploadBrokenError) Unwrap() error { return e.err }

// uploadReader hashes and counts what it passes on, and keeps its own read
// error: the store may not wrap it.
type uploadReader struct {
	r   io.Reader
	sum hash.Hash
	n   int64
	err error
}

func (u *uploadReader) Read(p []byte) (int, error) {
	n, err := u.r.Read(p)
	u.sum.Write(p[:n])
	u.n += int64(n)
	if err != nil && !errors.Is(err, io.EOF) {
		u.err = err
	}
	return n, err
}

func (h *Handler) storeConversationFile(ctx context.Context, id, key string, body io.Reader, size int64) error {
	in := &uploadReader{r: io.LimitReader(body, size), sum: sha256.New()}
	err := h.Files.Put(ctx, key, in)
	switch {
	case in.err != nil:
		return &uploadBrokenError{in.err}
	case err != nil:
		return fmt.Errorf("store the file: %w", err)
	case in.n != size:
		return &uploadBrokenError{io.ErrUnexpectedEOF}
	}
	return h.ConversationFiles.CompleteConversationFile(ctx, id, "sha256:"+hex.EncodeToString(in.sum.Sum(nil)))
}

// abandonConversationFile removes what a failed upload left. The sweep does
// it later when this fails.
func (h *Handler) abandonConversationFile(ctx context.Context, id, key string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fileAbandonTimeout) // ctx may be what ended the upload
	defer cancel()
	err := h.Files.Delete(ctx, key)
	if err == nil || storage.IsNotFound(err) {
		err = h.ConversationFiles.ForgetConversationFile(ctx, id)
	}
	if err != nil {
		h.Log.Warn("agents: abandon conversation file", "file_id", id, "err", err)
	}
}

// GetConversationFile handles GET
// /v1/agent-conversations/{id}/messages/{seq}/files/{name...}.
func (h *Handler) GetConversationFile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	m, err := h.conversationMessage(r, acct, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_conversation.file", err))
		return
	}
	h.ServeRunFile(w, r, m.RunID, r.PathValue("name"), m.Files)
}

// ChatFile handles GET /v1/agent-chat/messages/{seq}/files/{name...}.
func (h *Handler) ChatFile(w http.ResponseWriter, r *http.Request, acct state.Account, t agentstore.ConversationToken) {
	if prob := chatFilesOff(t); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	m, err := h.conversationMessage(r, acct, t.ConversationID)
	if err != nil {
		api.WriteProblem(w, h.chatProblem(w, acct, err))
		return
	}
	if !chatShowsFiles(m) {
		m.Files = nil
	}
	h.ServeRunFile(w, r, m.RunID, r.PathValue("name"), m.Files)
}

// conversationMessage reads the message the path names; one that does not
// exist has no files.
func (h *Handler) conversationMessage(r *http.Request, acct state.Account, conversationID string) (agentstore.Message, error) {
	seq, _ := strconv.ParseInt(r.PathValue("seq"), 10, 64) // 0 for no number
	if seq < 1 {
		return agentstore.Message{}, nil
	}
	found, err := h.conversationStore().ConversationMessages(r.Context(), acct.ID, conversationID, seq-1, 1)
	if err != nil || len(found) == 0 || found[0].Seq != seq {
		return agentstore.Message{}, err
	}
	return found[0], nil
}

// chatShowsFiles: a page gets the files of a turn that succeeded. What a
// failed one left is for the agent's owner.
func chatShowsFiles(m agentstore.Message) bool {
	return m.Role == agentstore.RoleUser || m.State() == api.AgentMessageDone
}

// UpdateConversation handles PATCH /v1/agent-conversations/{id}: the
// conversation's model budget, and the agent version of its next turns.
func (h *Handler) UpdateConversation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var body api.UpdateAgentConversationRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentRequestMaxBytes) {
		return
	}
	if prob := updateProblem(body); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if h.ConversationFiles == nil {
		api.WriteProblem(w, conversationProblem(agentstore.ErrConversationNotFound))
		return
	}
	c, err := h.ConversationFiles.UpdateConversation(r.Context(), acct.ID, r.PathValue("id"), agentstore.ConversationUpdate{
		BudgetMillicents: body.AIBudgetMillicents, Version: body.AgentVersion, Limits: agentstore.ConversationPlanLimits(acct.Plan)})
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_conversation.update", err))
		return
	}
	if body.AIBudgetMillicents != nil {
		h.Audit(r.Context(), "agent_conversation.budget_changed", acct.ID, map[string]any{"conversation_id": c.ID, "ai_budget_millicents": c.BudgetMillicents})
	}
	if body.AgentVersion != nil {
		h.Audit(r.Context(), "agent_conversation.version_changed", acct.ID, map[string]any{"conversation_id": c.ID, "version": c.AgentVersion})
	}
	httpkit.WriteJSON(w, http.StatusOK, conversationJSON(c))
}

func updateProblem(in api.UpdateAgentConversationRequest) *api.Problem {
	switch {
	case in.AIBudgetMillicents == nil && in.AgentVersion == nil:
		return api.ErrValidation("give ai_budget_millicents, where 0 removes the limit, or agent_version, where 0 is the version a new conversation would get")
	case in.AgentVersion != nil && *in.AgentVersion < 0:
		return api.ErrValidation("agent_version must be 0 or more")
	case in.AIBudgetMillicents != nil:
		return budgetProblem(*in.AIBudgetMillicents)
	}
	return nil
}

func budgetProblem(millicents int64) *api.Problem {
	if millicents < 0 || millicents > api.MaxOutboundAICostMillicents {
		return api.ErrValidation(fmt.Sprintf("ai_budget_millicents must be between 0 and %d", api.MaxOutboundAICostMillicents))
	}
	return nil
}

// messageFileIDs checks the files a message names.
func messageFileIDs(ids []string) *api.Problem {
	if len(ids) > api.AgentConversationMessageFilesMax {
		return filesRefused(http.StatusUnprocessableEntity, fmt.Sprintf("a message takes at most %d files", api.AgentConversationMessageFilesMax))
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if id = strings.ToLower(id); seen[id] {
			return filesRefused(http.StatusUnprocessableEntity, "a message names each file once")
		}
		seen[id] = true
	}
	return nil
}
