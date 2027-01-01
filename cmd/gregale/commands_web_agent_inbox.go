package main

// `gregale agent connect handoff`, `gregale agent connect questions` and
// `gregale agent questions` (dispatched as `web-agents ...`;
// ADR-20261223163000 decisions 12 and 13): the agent hands a chat to a person,
// and shows its owner what it could not answer.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	webAgentQuestionsUsage = "usage: gregale agent questions [--all] [--days N] [--limit N] [--path DIR]"

	webAgentHandoffTo     = "AGENT_HANDOFF_TO"
	webAgentHandoffFrom   = "AGENT_HANDOFF_FROM"
	webAgentHandoffLive   = "AGENT_HANDOFF_LIVE"
	webAgentSaveQuestions = "AGENT_SAVE_QUESTIONS"

	webAgentQuestionsBucket = "questions"
	webAgentCleanupPath     = "/v1/cleanup"
	webAgentCleanupSchedule = "17 3 * * *"
	webAgentQuestionDays    = 30 // the starter deletes older ones
	webAgentQuestionReads   = 8  // at once
	webAgentQuestionsMax    = 1000
)

var webAgentSlackChannel = regexp.MustCompile(`^(#[^\s,@#]{1,80}|[CG][A-Z0-9]{6,20})$`)

// webAgentQuestionKey is how the starter's questions.js names what it saves.
var webAgentQuestionKey = regexp.MustCompile(`^(un)?answered/\d{4}-\d\d-\d\d/\d{9}-[0-9a-f]{16}-\d+\.json$`)

// running reads what the deployed agent says about itself. ok is false for an
// agent from before these features.
func (c *webAgentConnect) running(ctx context.Context) (config map[string]any, ok bool, err error) {
	status, config, err := webAgentPlaceCall(ctx, http.MethodGet, webAgentPlaces.App(c.url)+"/config.json", nil, nil)
	if err != nil {
		return nil, false, err
	}
	_, ok = config["handoff"]
	return config, ok && status == http.StatusOK, nil
}

// turnOn stores the settings and waits until the agent reports the feature.
func (c *webAgentConnect) turnOn(ctx context.Context, names, values []string, on func(map[string]any) bool) error {
	if err := c.store(ctx, names, values); err != nil {
		return err
	}
	return c.waitFor(ctx, func() bool {
		config, ok, err := c.running(ctx)
		return err == nil && ok && on(config)
	})
}

// handoff sets who receives a chat when a visitor needs a person.
func (c *webAgentConnect) handoff(ctx context.Context) int {
	config, ok, err := c.running(ctx)
	if err != nil {
		return printErr("Could not reach the agent", err)
	}
	if _, knowsLive := config["live"]; !ok || c.live && !knowsLive {
		return printErr("Cannot connect this agent yet", errWebAgentOld)
	}
	names, values := []string{webAgentHandoffTo}, []string{c.to}
	slack := webAgentSlackChannel.MatchString(c.to)
	if c.live && !slack {
		return printErr("Invalid agent connect arguments", errors.New("--live needs a Slack channel: --to '#support'"))
	}
	if slack {
		if c.from != "" {
			return printErr("Invalid agent connect arguments", errors.New("--from is for email"))
		}
		secrets, err := c.client.ListSecrets(ctx, c.slug)
		if err != nil {
			return printErr("Could not read the agent's settings", err)
		}
		if !slices.ContainsFunc(secrets.Secrets, func(s api.AppSecretResponse) bool { return s.Key == webAgentSlackToken }) {
			return printErr("Handover is not set up", errors.New("the agent is not in Slack yet; run gregale agent connect slack first"))
		}
	} else {
		from, err := c.handoffSender(ctx)
		if err != nil {
			return printErr("Handover is not set up", err)
		}
		if _, err := c.client.BindEmail(ctx, c.slug, "production"); err != nil {
			return printErr("Could not let the agent send email", err)
		}
		names = append(names, webAgentHandoffFrom, api.CustomerEmailURLEnv)
		values = []string{c.to, from, strings.TrimRight(c.client.BaseURL(), "/") + "/v1/email"}
	}
	if c.live {
		names, values = append(names, webAgentHandoffLive), append(values, "on")
	} else if config["live"] == true {
		names, values = append(names, webAgentHandoffLive), append(values, "off")
	}
	if err := c.turnOn(ctx, names, values, func(config map[string]any) bool {
		return config["handoff"] == true && (config["live"] == true) == c.live
	}); err != nil {
		return printErr("Handover is not set up", err)
	}
	return c.done(webAgentConnection{Place: "handoff", Connected: true, Name: c.to}, func(out io.Writer) {
		PrintOK(out, "%s hands chats over to %s", c.name, c.to)
		if strings.HasPrefix(c.to, "#") || !strings.Contains(c.to, "@") {
			_, _ = fmt.Fprintf(out, "In that channel, type /invite @%s, or it cannot post there.\n", c.name)
		}
		if c.live {
			_, _ = fmt.Fprintln(out, "Reply in the chat's thread: the visitor reads it in the chat, and the agent stays quiet.\nStart a line with // for a note that stays in Slack. Write !agent to give the chat back to the agent.")
		}
		_, _ = fmt.Fprintf(out, "Try it: open %s and write \"I want to talk to a person\".\n", c.url)
	})
}

// handoffSender checks c.to and returns the address the mail comes from. Mail
// to the account's own address needs no domain.
func (c *webAgentConnect) handoffSender(ctx context.Context) (string, error) {
	account, err := c.client.Whoami(ctx)
	if err != nil {
		return "", fmt.Errorf("read your account: %w", err)
	}
	own := account.EmailVerified && account.Email != ""
	if c.to == "" {
		if !own {
			return "", errors.New("your account has no verified email address; name one with --to and --from, or a Slack channel")
		}
		c.to = account.Email
	}
	for _, address := range []string{c.to, c.from} {
		if parsed, err := mail.ParseAddress(address); address != "" && (err != nil || parsed.Address != address) {
			return "", fmt.Errorf("%q is not an email address or a Slack channel such as #support", address)
		}
	}
	toOwner := own && strings.EqualFold(c.to, account.Email)
	if c.from != "" {
		return c.from, c.checkSender(ctx, toOwner)
	}
	if !toOwner {
		return "", errors.New("name the sender with --from, an address on a domain you verified for email; only mail to your account's own address works without one")
	}
	domain, err := c.client.CreateEmailTestDomain(ctx)
	if err != nil {
		return "", fmt.Errorf("get your account's test domain: %w", err)
	}
	return "agent@" + domain.Name, nil
}

// checkSender refuses a --from address the account cannot send mail from, so
// that a visitor's request does not fail later. The test domain only reaches
// the account's own address.
func (c *webAgentConnect) checkSender(ctx context.Context, toOwner bool) error {
	_, name, _ := strings.Cut(c.from, "@")
	for page := (api.EmailPage{Limit: 100}); ; {
		domains, err := c.client.ListEmailDomains(ctx, page)
		if err != nil {
			return fmt.Errorf("read your email domains: %w", err)
		}
		for _, domain := range domains.Domains {
			if !strings.EqualFold(domain.Name, name) {
				continue
			}
			if domain.Status != "verified" {
				return fmt.Errorf("%s is not verified for email yet; its status is %s", domain.Name, domain.Status)
			}
			if domain.Test && !toOwner {
				return fmt.Errorf("%s is a test domain, which only sends to your account's own address", domain.Name)
			}
			return nil
		}
		if page.After = domains.Next; page.After == "" {
			return fmt.Errorf("you cannot send email from %s; add the domain first: gregale email domain create %s", name, name)
		}
	}
}

// questions turns on saving: a private bucket, a daily cleanup, then the
// switch. The cleanup comes before anything is saved.
func (c *webAgentConnect) questions(ctx context.Context) int {
	if _, ok, err := c.running(ctx); err != nil {
		return printErr("Could not reach the agent", err)
	} else if !ok {
		return printErr("Cannot connect this agent yet", errWebAgentOld)
	}
	if c.app.ProjectID != "" {
		return printErr("Questions are not saved", fmt.Errorf("%s belongs to a project; run gregale add bucket %s --app %s --env ENV, add a daily cron for %s, and set %s=on", c.slug, webAgentQuestionsBucket, c.slug, webAgentCleanupPath, webAgentSaveQuestions))
	}
	if err := addBucketBindingUnavailable(ctx, c.client); err != nil {
		return printErr("Questions are not saved", err)
	}
	if err := c.questionBucket(ctx); err != nil {
		return printErr("Questions are not saved", err)
	}
	if err := c.cleanupCron(ctx); err != nil {
		return printErr("Questions are not saved", err)
	}
	if err := c.turnOn(ctx, []string{webAgentSaveQuestions}, []string{"on"}, func(config map[string]any) bool {
		notice, _ := config["notice"].(string)
		return notice != ""
	}); err != nil {
		return printErr("Questions are not saved", err)
	}
	return c.done(webAgentConnection{Place: "questions", Connected: true}, func(out io.Writer) {
		PrintOK(out, "%s saves what visitors ask on your site, for %d days", c.name, webAgentQuestionDays)
		_, _ = fmt.Fprintf(out, "The chat tells visitors so. If you have a privacy policy, mention it there too.\nSee what it could not answer: gregale agent questions\nTurn it off: gregale env unset --app %s %s --restart\n", c.slug, webAgentSaveQuestions)
	})
}

func (c *webAgentConnect) cleanupCron(ctx context.Context) error {
	crons, err := c.client.ListCrons(ctx, c.slug)
	if err != nil {
		return fmt.Errorf("list crons: %w", err)
	}
	for _, cron := range crons {
		if cron.Path != webAgentCleanupPath {
			continue
		}
		if cron.Enabled {
			return nil
		}
		return fmt.Errorf("the cron that deletes old questions is off; turn it on first: gregale cron update %s --enable", cron.ID)
	}
	if _, err := c.client.CreateCron(ctx, c.slug, api.CreateCronRequest{AppID: c.app.ID, Schedule: webAgentCleanupSchedule, Path: webAgentCleanupPath}); err != nil {
		return fmt.Errorf("add the daily cron that deletes old questions: %w", err)
	}
	return nil
}

func (c *webAgentConnect) questionBucket(ctx context.Context) error {
	buckets, err := c.client.ListObjectBuckets(ctx, c.slug)
	if err != nil {
		return fmt.Errorf("list buckets: %w", err)
	}
	bucket, found, err := findAddObjectBucket(buckets.Items, webAgentQuestionsBucket, api.DefaultEnvScope)
	if err != nil {
		return err
	}
	if found && bucket.Public {
		return fmt.Errorf("the bucket %s is public; questions need a private one", bucket.Name)
	}
	if !found {
		if bucket, err = c.client.CreateObjectBucket(ctx, c.slug, api.CreateObjectBucketRequest{Name: webAgentQuestionsBucket, Scope: api.DefaultEnvScope}); err != nil {
			return fmt.Errorf("create a bucket: %w", err)
		}
	}
	if bucket, err = waitForObjectBucket(ctx, c.client, c.slug, bucket, addResourceDefaultWait); err != nil {
		return err
	}
	if found { // another use of the same name; do not mix the two
		keys, err := c.questionKeys(ctx, bucket.ID, "")
		if err != nil {
			return fmt.Errorf("read the bucket %s: %w", bucket.Name, err)
		}
		if i := slices.IndexFunc(keys, func(key string) bool { return !webAgentQuestionKey.MatchString(key) }); i >= 0 {
			return fmt.Errorf("the bucket %s already holds other files, such as %q; move them to another bucket first", bucket.Name, keys[i])
		}
	}
	bindings, err := c.client.ListObjectStorageComputeBindings(ctx, c.slug, bucket.ID)
	if err != nil {
		return fmt.Errorf("list bucket bindings: %w", err)
	}
	prefix := defaultAddBucketBindingPrefix(bucket.Name)
	if binding, found := findAddBucketBinding(bindings.Items, bucket.Scope, prefix); found {
		if binding.Credential.Permission != api.ObjectBucketPermissionReadWrite || binding.KeyPrefix != "" || binding.Keyless {
			return fmt.Errorf("the agent's binding %s to the bucket %s must be read_write, for the whole bucket and with a stored key; remove it and run this again", binding.ID, bucket.Name)
		}
		return nil
	}
	if _, err := c.client.CreateObjectStorageComputeBinding(ctx, c.slug, bucket.ID, api.CreateObjectStorageComputeBindingRequest{
		Label: "agent", Permission: api.ObjectBucketPermissionReadWrite, Prefix: prefix,
	}); err != nil {
		return fmt.Errorf("give the agent access to the bucket: %w", err)
	}
	return nil
}

// webAgentQuestion is one saved answer, as the starter writes it.
type webAgentQuestion struct {
	At         time.Time `json:"at"`
	Chat       string    `json:"chat"`
	Question   string    `json:"question"`
	Answer     string    `json:"answer"`
	Unanswered []string  `json:"unanswered"`
	SignedIn   bool      `json:"signed_in"`
}

func cmdWebAgentQuestions(args []string) int {
	fs := newFlagSet("web-agents questions", flag.ContinueOnError)
	dir := fs.String("path", ".", "the agent's directory")
	all := fs.Bool("all", false, "also show what it answered")
	days := fs.Int("days", webAgentQuestionDays, "how many days to look back")
	limit := fs.Int("limit", 50, "how many to show, newest first")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 0 || *days < 1 || *days > webAgentQuestionDays || *limit < 1 || *limit > webAgentQuestionsMax {
		return printErr("Invalid agent questions arguments", fmt.Errorf("%s (days 1-%d, limit 1-%d)", webAgentQuestionsUsage, webAgentQuestionDays, webAgentQuestionsMax))
	}
	c := &webAgentConnect{dir: *dir}
	if err := c.checkFiles("questions"); err != nil {
		return printErr("Cannot read this agent's questions", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	c.client = client
	ctx := context.Background()
	questions, more, err := c.readQuestions(ctx, *all, *days, *limit)
	if err != nil {
		return printErr("Could not read the questions", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"app": c.slug, "questions": questions, "more": more}))
	}
	printWebAgentQuestions(osStdout, questions, *all, *days, more)
	return 0
}

// readQuestions returns the newest questions. more is true when limit left
// some out.
func (c *webAgentConnect) readQuestions(ctx context.Context, all bool, days, limit int) (questions []webAgentQuestion, more bool, err error) {
	buckets, err := c.client.ListObjectBuckets(ctx, c.slug)
	if err != nil {
		return nil, false, err
	}
	found, ok, err := findAddObjectBucket(buckets.Items, webAgentQuestionsBucket, api.DefaultEnvScope)
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, false, errors.New("the agent does not save questions; turn it on with gregale agent connect questions")
	}
	bucket := found.ID
	kinds := []string{"unanswered"}
	if all {
		kinds = append(kinds, "answered")
	}
	var keys []string
	for day := 0; day < days && len(keys) <= limit; day++ {
		var today []string
		for _, kind := range kinds {
			found, err := c.questionKeys(ctx, bucket, kind+"/"+time.Now().UTC().AddDate(0, 0, -day).Format(time.DateOnly)+"/")
			if err != nil {
				return nil, false, err
			}
			today = append(today, found...)
		}
		// A name starts with its time of day.
		slices.SortFunc(today, func(a, b string) int { return strings.Compare(path.Base(b), path.Base(a)) })
		keys = append(keys, today...)
	}
	if more = len(keys) > limit; more {
		keys = keys[:limit]
	}
	questions = make([]webAgentQuestion, len(keys))
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(webAgentQuestionReads)
	for i, key := range keys {
		group.Go(func() error {
			return c.readQuestion(ctx, bucket, key, &questions[i])
		})
	}
	return questions, more, group.Wait()
}

func (c *webAgentConnect) questionKeys(ctx context.Context, bucket, prefix string) ([]string, error) {
	var keys []string
	for cursor := ""; ; {
		page, err := c.client.ListBucketObjects(ctx, c.slug, bucket, prefix, cursor, 1000)
		if err != nil {
			return nil, err
		}
		for _, object := range page.Items {
			keys = append(keys, object.Key)
		}
		if cursor = page.NextCursor; cursor == "" {
			return keys, nil
		}
	}
}

func (c *webAgentConnect) readQuestion(ctx context.Context, bucket, key string, into *webAgentQuestion) error {
	signed, err := c.client.SignBucketObject(ctx, c.slug, bucket, api.ObjectSignRequest{Method: http.MethodGet, Key: key})
	if err != nil {
		return fmt.Errorf("read %s: %w", key, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, signed.URL, nil)
	if err != nil {
		return fmt.Errorf("read %s: %w", key, err)
	}
	for name, value := range signed.Headers {
		req.Header.Set(name, value)
	}
	res, err := webAgentPlaceHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("read %s from storage failed", key) // the cause holds the signed address
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("read %s: storage answered %d", key, res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, webAgentReplyMaxBytes)).Decode(into); err != nil {
		return fmt.Errorf("read %s: %w", key, err)
	}
	return nil
}

// printWebAgentQuestions writes text strangers typed, so it goes through
// terminalSafe.
func printWebAgentQuestions(out io.Writer, questions []webAgentQuestion, all bool, days int, more bool) {
	if len(questions) == 0 {
		what := "It answered every question"
		if all {
			what = "Nobody asked anything"
		}
		_, _ = fmt.Fprintf(out, "%s in the last %d days.\n", what, days)
		return
	}
	missed := false
	for _, q := range questions {
		at := q.At.Local().Format("2006-01-02 15:04")
		if !all {
			for _, question := range q.Unanswered {
				_, _ = fmt.Fprintf(out, "%s  %s\n", at, webAgentLine(question, 200))
			}
			continue
		}
		mark := ""
		if len(q.Unanswered) > 0 {
			mark, missed = "  (not answered)", true
		}
		_, _ = fmt.Fprintf(out, "%s%s\n  Q: %s\n  A: %s\n", at, mark, webAgentLine(q.Question, 300), webAgentLine(q.Answer, 300))
	}
	if more {
		_, _ = fmt.Fprintf(out, "\nOnly the newest %d are shown; see more with --limit.\n", len(questions))
	}
	if !all || missed {
		_, _ = fmt.Fprintln(os.Stderr, "\nAdd the answers to a file in knowledge/, then run gregale deploy.")
	}
}

func webAgentLine(text string, limit int) string {
	line := terminalSafe(strings.Join(strings.Fields(text), " "))
	if short := firstRunes(line, limit); short != line {
		return short + "…"
	}
	return line
}
