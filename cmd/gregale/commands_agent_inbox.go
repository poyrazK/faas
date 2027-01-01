package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Your people take over your customers' chats (ADR-20270101104445).

// personFlag collects --person values.
type personFlag []api.AgentInboxPerson

func (p *personFlag) String() string {
	if *p != nil && len(*p) == 0 {
		return agentOfferNone // given, and so not missing
	}
	out := make([]string, 0, len(*p))
	for _, person := range *p {
		out = append(out, person.Email+"="+person.Name)
	}
	return strings.Join(out, " ")
}

func (p *personFlag) Set(value string) error {
	if value == agentOfferNone {
		*p = personFlag{}
		return nil
	}
	email, name, ok := strings.Cut(value, "=")
	email, name = strings.TrimSpace(email), strings.TrimSpace(name)
	if !ok || email == "" || name == "" {
		return errors.New("give EMAIL=NAME, such as ana@example.com=Ana, or none")
	}
	*p = append(*p, api.AgentInboxPerson{Email: email, Name: name})
	return nil
}

func agentOfferInbox(ctx context.Context, c *Client, _ *agentOfferFlags) (any, error) {
	return c.GetAgentInbox(ctx)
}

func agentOfferInboxSet(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return c.PutAgentInbox(ctx, api.AgentInboxRequest{People: slices.Concat([]api.AgentInboxPerson{}, f.people)})
}

func agentOfferChats(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return c.ListAgentChats(ctx, f.all)
}

// agentOfferChatGet reads the whole chat.
func agentOfferChatGet(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	out := api.CustomerAgentMessageList{Items: []api.CustomerAgentMessage{}}
	for after := int64(0); ; {
		page, err := c.ListAgentChatMessages(ctx, f.arg, after)
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, page.Items...)
		if page.NextAfter <= after {
			return out, nil
		}
		after = page.NextAfter
	}
}

func agentOfferChatJoin(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	conv, err := c.JoinAgentChat(ctx, f.arg, f.name)
	return agentOfferDone{OK: true, Message: fmt.Sprintf("You have the chat, and the agent is quiet. The customer reads your name as %s. Hand it back with gregale agent offer chat leave %s.", terminalSafe(f.name), conv.ID)}, err
}

func agentOfferChatAnswer(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	return c.AnswerAgentChat(ctx, f.arg, api.AgentInboxMessageRequest{Message: f.message})
}

func agentOfferChatLeave(ctx context.Context, c *Client, f *agentOfferFlags) (any, error) {
	_, err := c.LeaveAgentChat(ctx, f.arg)
	return agentOfferDone{OK: true, Message: "The agent has the chat again. It answers the customer's next message."}, err
}

func printAgentInbox(tw io.Writer, v api.AgentInbox) {
	if len(v.People) == 0 {
		_, _ = fmt.Fprintln(tw, "Nobody answers your customers. Name people with gregale agent offer inbox set --person ana@example.com=Ana.")
		return
	}
	_, _ = fmt.Fprintf(tw, "Inbox page\t%s\n\nEMAIL\tNAME\n", v.URL)
	for _, p := range v.People {
		_, _ = fmt.Fprintf(tw, "%s\t%s\n", terminalSafe(p.Email), terminalSafe(p.Name))
	}
}

func printAgentChats(tw io.Writer, v api.AgentInboxChatList) {
	_, _ = fmt.Fprintln(tw, "CHAT\tAGENT\tCUSTOMER\tSTATE\tASKED\tWHY")
	for _, c := range v.Items {
		state, asked := "agent", "-"
		switch c.State {
		case "waiting":
			state = "waiting for a person"
		case "joined":
			state = terminalSafe(c.Person) + " has it"
			if c.AnswerDueAt != nil {
				state += ", answer by " + c.AnswerDueAt.UTC().Format(time.RFC3339)
			}
		}
		if c.AskedAt != nil {
			asked = c.AskedBy + " " + c.AskedAt.UTC().Format(time.RFC3339)
		}
		customer := terminalSafe(terminalSafeLine(c.Customer, 40))
		if c.Visitor {
			customer = "website visitor"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", c.ID, c.Agent, customer, state, asked, dashIfEmpty(terminalSafe(terminalSafeLine(c.Reason, 80))))
	}
	if v.More {
		_, _ = fmt.Fprintln(tw, "\nThere are more chats; these come first.")
	}
}

func printAgentChatMessages(w io.Writer, items []api.CustomerAgentMessage) {
	for _, m := range items {
		who := "customer"
		switch m.Role {
		case "assistant":
			who = "agent"
		case "person":
			who = terminalSafe(m.Author)
		}
		_, _ = fmt.Fprintf(w, "[%s] %s:\n%s\n\n", m.CreatedAt.UTC().Format(time.RFC3339), who, terminalSafe(m.Content))
	}
}
