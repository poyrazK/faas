package mcpmanagement

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

const reportDocsProblemTool = "gregale_report_docs_problem"

type docsReportArgs struct {
	Page     string `json:"page"`
	Section  string `json:"section,omitempty"`
	Feedback string `json:"feedback" jsonschema:"What is wrong and what is true. No secrets, personal data or private code."`
}

type docsReportView struct {
	Reported bool   `json:"reported"`
	ID       string `json:"id"`
	Page     string `json:"page"`
	Section  string `json:"section,omitempty"`
}

// reportDocsProblem sends one report about a docs page to Gregale
// (ADR-20261223190000). Credentials the agent pasted by mistake are redacted
// before the text leaves this process.
func (m *management) reportDocsProblem(ctx context.Context, args docsReportArgs) (any, error) {
	page, section, err := docsPageRef(args.Page)
	if err != nil {
		return nil, err
	}
	if s := strings.TrimSpace(args.Section); s != "" {
		section = s
	}
	feedback := strings.TrimSpace(m.clean(args.Feedback))
	if feedback == "" {
		return nil, invalid("invalid_argument", "feedback must say what is wrong with the page")
	}
	if n := utf8.RuneCountInString(feedback); n > api.DocsFeedbackMessageMaxChars {
		return nil, invalid("invalid_argument", fmt.Sprintf("feedback is %d characters; send at most %d", n, api.DocsFeedbackMessageMaxChars))
	}
	out, err := m.client.SubmitDocsFeedback(ctx, api.DocsFeedbackRequest{Page: page, Section: m.clean(section), Feedback: feedback})
	if err != nil {
		return nil, err
	}
	return docsReportView{Reported: true, ID: out.ID, Page: out.Page, Section: out.Section}, nil
}
