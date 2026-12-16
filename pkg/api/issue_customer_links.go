package api

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Issue customer links (ADR-20261209093623 slice 4): the customers
// (platform tenants) an owner linked to a canonical issue. When the issue
// resolves, the gregale.issues issue.resolved event carries them as
// linked_customers (IDs and external refs only).

// Link sources.
const (
	IssueCustomerLinkSourceManual   = "manual"
	IssueCustomerLinkSourceAffected = "affected"
)

// IssueCustomerLink is one linked customer.
type IssueCustomerLink struct {
	CustomerID  string    `json:"customer_id"`
	ExternalRef string    `json:"external_ref"`
	Name        string    `json:"name"`
	Status      string    `json:"status"`
	Source      string    `json:"source"`
	LinkedBy    string    `json:"linked_by,omitempty"`
	LinkedAt    time.Time `json:"linked_at"`
}

// IssueCustomerLinks is the response of the issue customer endpoints.
// IssueID is the canonical issue the links live on. Added counts the
// customers this request linked; Skipped counts the affected customers
// left out because the issue reached IssueCustomerLinksMax.
type IssueCustomerLinks struct {
	IssueID   string              `json:"issue_id"`
	Customers []IssueCustomerLink `json:"customers"`
	Limit     int                 `json:"limit"`
	Added     int64               `json:"added,omitempty"`
	Skipped   int64               `json:"skipped,omitempty"`
}

// LinkIssueCustomersRequest names customers by tenant UUID or
// "ref:<external_ref>". Affected also links every verified customer the
// issue has hurt so far, most events first, up to the cap.
type LinkIssueCustomersRequest struct {
	Customers []string `json:"customers,omitempty"`
	Affected  bool     `json:"affected,omitempty"`
}

// IssueCustomerRefPrefix marks a customer named by its external ref.
const IssueCustomerRefPrefix = "ref:"

// Validate checks the request's shape; names resolve in apid.
func (r LinkIssueCustomersRequest) Validate() error {
	if len(r.Customers) == 0 && !r.Affected {
		return errors.New("name at least one customer or set affected")
	}
	if len(r.Customers) > IssueCustomerLinkBatchMax {
		return errors.New("too many customers in one request")
	}
	for _, c := range r.Customers {
		if err := ValidateIssueCustomerName(c); err != nil {
			return err
		}
	}
	return nil
}

// ValidateIssueCustomerName accepts a tenant UUID or "ref:<external_ref>".
func ValidateIssueCustomerName(name string) error {
	if ref, ok := strings.CutPrefix(name, IssueCustomerRefPrefix); ok {
		if ref == "" || len(ref) > 256 {
			return errors.New("customer ref must be 1 to 256 bytes")
		}
		return nil
	}
	if id, err := uuid.Parse(name); err != nil || id == uuid.Nil {
		return errors.New("customer must be a tenant UUID or ref:<external_ref>")
	}
	return nil
}
