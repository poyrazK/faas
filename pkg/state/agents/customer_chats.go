package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Conversations a customer holds with an offered agent (ADR-20261222164500
// amendment 9). Every message is one run the customer starts: it is priced,
// counted and refused as one.

var (
	// ErrCustomerChatOff means the agent is not offered for conversations.
	ErrCustomerChatOff = errors.New("agents: customers cannot chat with this agent")
	// ErrCustomerConversation means only the tenant that holds the
	// conversation sends messages: each is charged to it.
	ErrCustomerConversation = errors.New("agents: the conversation is the customer's own")
)

// CustomerLimitConversations is the limit on a customer's open conversations.
const CustomerLimitConversations = "agent_conversations"

// CustomerChat opens a conversation the tenant holds itself.
type CustomerChat struct {
	// FilesID is one of the tenant's uploads, which the conversation keeps.
	FilesID     string
	CheckInputs func(schema string) error
	// VisitorSession is set for somebody who has not signed in: the session
	// that gets the conversation.
	VisitorSession string
}

// StartCustomerConversation opens a tenant's own conversation with its first
// message. What a customer sends is untrusted, so every turn starts tainted.
func (s *Store) StartCustomerConversation(ctx context.Context, accountID, tenantID string, n NewConversation) (Conversation, bool, error) {
	n.AccountID, n.TenantID, n.Untrusted, n.Message.TenantID = accountID, tenantID, true, tenantID
	if n.DedupeKey != "" {
		n.DedupeKey = customerDedupePrefix + n.DedupeKey
	}
	return s.StartConversation(ctx, n)
}

// checkCustomerChat refuses a conversation whose first message would be, and
// bounds how many customers keep open.
func (s *Store) checkCustomerChat(ctx context.Context, tx pgx.Tx, n NewConversation, agent Agent) error {
	offer, err := s.customerOffer(ctx, tx, n.AccountID, n.TenantID, agent.Name)
	if err != nil {
		return err
	}
	if !offer.Chat {
		return ErrCustomerChatOff
	}
	if n.Customer.FilesID != "" && !isUUID(n.Customer.FilesID) {
		return ErrCustomerFilesNotFound
	}
	if err := n.Customer.CheckInputs(offer.InputSchema); err != nil {
		return err
	}
	if n.Customer.VisitorSession != "" {
		return nil // visitors' messages a day bound their conversations, which take no customer's place
	}
	open, err := s.q.CountCustomerConversations(ctx, tx, sqlc.CountCustomerConversationsParams{TenantID: n.TenantID, AccountID: n.AccountID})
	if err != nil {
		return fmt.Errorf("count customers' conversations: %w", err)
	}
	if open.TenantOpen >= api.AgentCustomerConversationsMax {
		return &CustomerLimitError{Limit: CustomerLimitConversations, Max: api.AgentCustomerConversationsMax, Observed: int64(open.TenantOpen) + 1}
	}
	if int(open.AccountOpen) >= api.AgentCustomerShare(n.Limits.Open) {
		return ErrCustomerShareFull
	}
	return nil
}

// CustomerConversation reads one of the tenant's own conversations. One its
// seller opened for it is ErrConversationNotFound.
func (s *Store) CustomerConversation(ctx context.Context, accountID, tenantID, id string) (Conversation, error) {
	c, err := s.Conversation(ctx, accountID, id)
	if err == nil && (!c.CustomerStarted || c.TenantID != tenantID) {
		err = ErrConversationNotFound
	}
	if err != nil {
		return Conversation{}, err
	}
	return c, nil
}
