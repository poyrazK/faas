package main

// Changing a conversation (ADR-20261224213000 amendment 8): another answer to
// the last message, and another version of the agent.

import (
	"context"
	"errors"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
)

// retryAgentConversation asks again: it sends the last message once more, or
// another text in its place.
func retryAgentConversation(ctx context.Context, client *Client, f *agentConversationFlags) int {
	const failed = "Could not send the message again"
	id, req := f.fs.Arg(0), api.SendAgentMessageRequest{}
	var err error
	if f.fs.NArg() == 2 {
		if req.Content, err = agentMessageArgument(f.fs.Arg(1)); err != nil {
			return printErr(failed, err)
		}
	}
	if err := checkConversationFiles(f.files); err != nil {
		return printErr(failed, err)
	}
	if req.Replaces, err = lastUserMessage(ctx, client, id); err != nil {
		return printErr(failed, err)
	}
	if len(f.files) > 0 { // else it keeps the files of the message it replaces
		if req.Files, err = uploadConversationFiles(ctx, client, id, f.files); err != nil {
			return printErr(failed, err)
		}
	}
	return sendAgentMessage(ctx, client, f, id, req)
}

// lastUserMessage is the seq of the last message a user sent. Behind it are at
// most the replies to those that waited with it.
func lastUserMessage(ctx context.Context, client *Client, id string) (int64, error) {
	conv, err := client.GetAgentConversation(ctx, id)
	if err != nil {
		return 0, err
	}
	const tail = 2 * (api.AgentConversationQueuedMax + 1)
	page, err := client.ListAgentConversationMessages(ctx, id, max(0, int64(conv.MessageCount)-tail), tail)
	if err != nil {
		return 0, err
	}
	for i := len(page.Items) - 1; i >= 0; i-- {
		if page.Items[i].Role != agentConversationAssistant {
			return page.Items[i].Seq, nil
		}
	}
	return 0, errors.New("the conversation has no message yet")
}

// setAgentConversationVersion moves the conversation's next turns to another
// version of its agent.
func setAgentConversationVersion(ctx context.Context, client *Client, f *agentConversationFlags) int {
	const failed = "Could not change the agent version"
	version := 0
	if raw := f.fs.Arg(1); raw != "latest" {
		var err error
		if version, err = strconv.Atoi(raw); err != nil || version < 1 {
			return printErr(failed, errors.New("give a version number, or latest for the one a new conversation would get"))
		}
	}
	got, err := client.UpdateAgentConversation(ctx, f.fs.Arg(0), api.UpdateAgentConversationRequest{AgentVersion: &version})
	return showAgentConversation(got, err, failed)
}
