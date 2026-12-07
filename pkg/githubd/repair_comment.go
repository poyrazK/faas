package githubd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubrepair"
)

type repairCommentActor struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	Type  string `json:"type"`
}

func decodeRepairComment(body []byte) (githubrepair.Comment, error) {
	var out githubrepair.Comment
	var event struct {
		Action       string `json:"action"`
		Installation struct {
			ID int64 `json:"id"`
		} `json:"installation"`
		Repository struct {
			ID       int64  `json:"id"`
			FullName string `json:"full_name"`
		} `json:"repository"`
		Issue struct {
			Number      int       `json:"number"`
			PullRequest *struct{} `json:"pull_request"`
		} `json:"issue"`
		Comment struct {
			ID   int64              `json:"id"`
			Body string             `json:"body"`
			User repairCommentActor `json:"user"`
		} `json:"comment"`
		Sender repairCommentActor `json:"sender"`
	}
	if err := json.Unmarshal(body, &event); err != nil {
		return out, err
	}
	if event.Action != "created" || event.Issue.PullRequest == nil || strings.TrimSpace(event.Comment.Body) != "@gregale repair" ||
		event.Sender.Type != "User" || event.Comment.User.Type != "User" || event.Sender.ID != event.Comment.User.ID ||
		!strings.EqualFold(event.Sender.Login, event.Comment.User.Login) {
		return out, ErrIgnored
	}
	login := event.Sender.Login
	if event.Installation.ID <= 0 || event.Repository.ID <= 0 || event.Issue.Number <= 0 || event.Issue.Number > 2147483647 ||
		event.Comment.ID <= 0 || event.Sender.ID <= 0 || !api.ValidAgentRepository(event.Repository.FullName) ||
		login == "" || len(login) > 39 || strings.ContainsFunc(login, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-')
	}) {
		return out, errors.New("invalid GitHub repair comment identity")
	}
	return githubrepair.Comment{
		InstallationID: event.Installation.ID, RepositoryID: event.Repository.ID, PRNumber: event.Issue.Number,
		CommentID: event.Comment.ID, Repository: event.Repository.FullName, AuthorID: event.Sender.ID, AuthorLogin: login,
	}, nil
}

func (s *Service) handleRepairComment(ctx context.Context, body []byte) error {
	comment, err := decodeRepairComment(body)
	if errors.Is(err, ErrIgnored) {
		return nil
	}
	if err != nil {
		return unprocessableWebhook(err)
	}
	if s.RepairComments == nil {
		return errors.New("GitHub repair request storage unavailable")
	}
	return s.RepairComments.Enqueue(ctx, comment)
}
