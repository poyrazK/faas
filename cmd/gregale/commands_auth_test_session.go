package main

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/authdev"
	"github.com/onebox-faas/faas/pkg/authsettings"
)

const authTestSessionUsage = "usage: gregale auth test-session (NAME | --url URL | --local [--port N]) ADDRESS [--access-token] [--admin-key-stdin]"

// cmdAuthTestSession signs a test address (a .test email address or +1 555
// 555 0100 to 0199) in without any message and prints the session, for API
// tests that skip the sign-in pages (ADR-20261129091127). A real Auth app
// needs an admin key with users:write and test users on; `gregale auth dev`
// needs neither.
func cmdAuthTestSession(args []string) int {
	fs := newFlagSet("auth test-session", flag.ContinueOnError)
	target := fs.String("url", "", "the Auth app's URL, for a staging or preview scope")
	local := fs.Bool("local", false, "the local Auth app from `gregale auth dev`")
	port := fs.Int("port", authDevDefaultPort, "with --local, the port `gregale auth dev` listens on")
	tokenOnly := fs.Bool("access-token", false, "print only the access token")
	keyStdin := fs.Bool("admin-key-stdin", false, "read the admin key from stdin (prompted on a terminal)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	named := fs.NArg() == 2
	if (fs.NArg() != 1 && !named) || btoi(named)+btoi(*target != "")+btoi(*local) != 1 || (named && !api.ValidAppSlug(fs.Arg(0))) {
		PrintUsage(os.Stderr, authTestSessionUsage, "auth")
		return 1
	}
	body, err := authTestSessionBody(fs.Arg(fs.NArg() - 1))
	if err != nil {
		return printErr("Not a test address", err)
	}
	origin, key, code := authTestSessionTarget(fs.Arg(0), named, *target, *local, *port, *keyStdin)
	if code != 0 {
		return code
	}
	var session map[string]any
	if err := authAdminCall(http.MethodPost, origin, key, "/admin/v1/test-sessions", body, &session); err != nil {
		return printErr("Could not create a test session", authTestSessionHint(err))
	}
	if *tokenOnly {
		token, _ := session["access_token"].(string)
		_, _ = fmt.Fprintln(osStdout, token)
		return 0
	}
	return jsonOut(writeJSON(session))
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// authTestSessionBody names a test address by email or phone number.
func authTestSessionBody(address string) (map[string]string, error) {
	if strings.Contains(address, "@") {
		if !authdev.TestEmail(address) {
			return nil, fmt.Errorf("%s is not a test address; test email addresses end in .test with letters, digits and hyphens in each label, such as ci@shop.test", address)
		}
		return map[string]string{"email": address}, nil
	}
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, address)
	if len(digits) != 11 || !strings.HasPrefix(digits, "155555501") {
		return nil, fmt.Errorf("%s is not a test number; test numbers are +1 555 555 0100 to 0199", address)
	}
	return map[string]string{"phone": "+" + digits}, nil
}

// authTestSessionTarget resolves the Auth app's origin and the admin key.
// The local Auth app takes no key.
func authTestSessionTarget(slug string, named bool, target string, local bool, port int, keyStdin bool) (origin, key string, code int) {
	if named {
		return authAdminTarget(slug, keyStdin)
	}
	if local {
		if port < 1 || port > 65535 {
			return "", "", printErr("Invalid flags", errors.New("--port must be 1 to 65535"))
		}
		return fmt.Sprintf("http://localhost:%d", port), "local", 0
	}
	parsed, err := url.Parse(target)
	if err != nil || !authsettings.RedirectURL(target) || parsed.Host == "" {
		return "", "", printErr("Invalid flags", errors.New("--url must be the Auth app's HTTPS URL"))
	}
	key, _, err = readRealtimeEndpointSecret("", keyStdin, "admin-key", "Auth admin key: ", 128, true)
	if err != nil || !authAdminKeyFormat.MatchString(key) {
		return "", "", printErr("Invalid admin key", errors.New("expected a key from `gregale auth admin-key create`"))
	}
	return parsed.Scheme + "://" + parsed.Host, key, 0
}

// authTestSessionHint explains the refusals a first try usually meets.
func authTestSessionHint(err error) error {
	switch msg := err.Error(); {
	case strings.Contains(msg, "test_users_off"):
		return fmt.Errorf("%w: test users are off in this Auth app; turn them on in a staging or preview environment with `gregale auth config NAME --env staging --test-users on --test-code CODE`, then pass that environment's Auth URL with --url (NAME alone reaches the default environment)", err)
	case strings.Contains(msg, "admin_key_scope"):
		return fmt.Errorf("%w: the admin key needs the users:write scope", err)
	case strings.Contains(msg, "phone_sign_in_off"):
		return fmt.Errorf("%w: test numbers need phone sign-in (--sms); use a .test email address instead", err)
	}
	return err
}
