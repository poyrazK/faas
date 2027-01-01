package api

import (
	"context"
	"time"
)

// The widget that puts a seller's agents on its own sites
// (ADR-20261231165000).

const (
	CodeAgentWidgetNotFound = "agent_widget_not_found"
	// CodeAgentWidgetSite: the widget may not be shown on this site.
	CodeAgentWidgetSite = "agent_widget_site_not_allowed"
	// CodeAgentWidgetVisitors: visitors can send messages only while the
	// public page takes sign-ups.
	CodeAgentWidgetVisitors = "agent_widget_visitors_unavailable"
	// CodeAgentVisitorSignIn: the visitor must sign in to go on.
	CodeAgentVisitorSignIn = "agent_visitor_sign_in"
	// AgentWarningWidgetNoSignIn: a visitor of the widget can only sign in
	// through the site itself.
	AgentWarningWidgetNoSignIn = "agent_widget_no_email_sign_in"
	// AgentWarningVisitorsNoAgent: no agent answers visitors.
	AgentWarningVisitorsNoAgent = "agent_widget_visitors_no_agent"
	// AgentWarningVisitorsSuspended: the seller suspended the tenant visitors
	// share, so none can send a message.
	AgentWarningVisitorsSuspended = "agent_widget_visitors_suspended"
	// AgentWarningVisitorsShare: visitors stop before their limit a day,
	// because the account's other runs need the rest.
	AgentWarningVisitorsShare = "agent_widget_visitors_share"
)

// AgentWidgetRequest is the body of PUT /v1/account/agent-widget. It replaces
// the settings and keeps the key.
type AgentWidgetRequest struct {
	// Sites are the origins that may show the widget, such as
	// https://www.example.com. http is only for localhost.
	Sites []string `json:"sites"`
	// VisitorMessages is how many messages a visitor may send before signing
	// in; 0, the default, is none.
	VisitorMessages int `json:"visitor_messages,omitempty"`
	// VisitorMessagesPerDay bounds the messages of all such visitors in one
	// UTC day; 0 means the default.
	VisitorMessagesPerDay int `json:"visitor_messages_per_day,omitempty"`
}

// AgentWidget is a seller's widget.
type AgentWidget struct {
	Key                   string   `json:"key"`
	Sites                 []string `json:"sites"`
	VisitorMessages       int      `json:"visitor_messages"`
	VisitorMessagesPerDay int      `json:"visitor_messages_per_day"`
	// Script is the tag to put in the pages of the sites.
	Script    string              `json:"script"`
	Warnings  []AgentOfferWarning `json:"warnings,omitempty"`
	UpdatedAt time.Time           `json:"updated_at"`
}

// AgentWidgetView is the body of GET /v1/customer-agents/widget/public: the
// public page as the widget shows it.
type AgentWidgetView struct {
	PublicAgentPage
	// EmailSignIn is false when only the site itself can sign people in.
	EmailSignIn bool `json:"email_sign_in"`
	// VisitorMessages is how many messages a visitor may send first, to the
	// agents VisitorAgents names.
	VisitorMessages int      `json:"visitor_messages"`
	VisitorAgents   []string `json:"visitor_agents"`
}

// AgentWidgetSignupRequest is the body of
// POST /v1/customer-agents/widget/signup. PageURL is the page of the site the
// emailed link opens; its query and fragment are dropped.
type AgentWidgetSignupRequest struct {
	Key     string `json:"key"`
	Email   string `json:"email"`
	PageURL string `json:"page_url"`
}

// OpenAgentWidgetRequest is the body of POST /v1/customer-agents/widget/session.
// Exactly one of Link, Signup and Visitor says who it is for.
type OpenAgentWidgetRequest struct {
	Key string `json:"key"`
	// Site is the origin of the page that shows the widget.
	Site string `json:"site"`
	// Link is the secret of a link the seller's backend made for a customer.
	Link string `json:"link,omitempty"`
	// Signup is the secret of an emailed link.
	Signup string `json:"signup,omitempty"`
	// Visitor starts a session for somebody who has not signed in.
	Visitor bool `json:"visitor,omitempty"`
}

// GetAgentWidget reads the seller's widget.
func (c *Client) GetAgentWidget(ctx context.Context) (AgentWidget, error) {
	var out AgentWidget
	return out, c.do(ctx, "GET", "/v1/account/agent-widget", nil, &out)
}

// PutAgentWidget opens the widget or changes it.
func (c *Client) PutAgentWidget(ctx context.Context, req AgentWidgetRequest) (AgentWidget, error) {
	var out AgentWidget
	return out, c.do(ctx, "PUT", "/v1/account/agent-widget", req, &out)
}

// DeleteAgentWidget takes the widget off every site. Its key stays.
func (c *Client) DeleteAgentWidget(ctx context.Context) error {
	return c.do(ctx, "DELETE", "/v1/account/agent-widget", nil, nil)
}
