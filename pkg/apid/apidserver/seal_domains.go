package apidserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/sealdomain"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// Seal domains in apid (ADR 20261022111812). apid seals values for other
// daemons but holds only their public recipients: it cannot open an
// outbound credential or, once the runtime domain is in force, a runtime
// secret after it has sealed it.
const (
	envSealDomainOutboundRecipient = "FAAS_SEAL_DOMAIN_OUTBOUND_RECIPIENT_PATH"
	envSealDomainOutboundWrites    = "FAAS_SEAL_DOMAIN_OUTBOUND_WRITES"
	envSealDomainRuntimeRecipient  = "FAAS_SEAL_DOMAIN_RUNTIME_RECIPIENT_PATH"
	envSealDomainRuntimeWrites     = "FAAS_SEAL_DOMAIN_RUNTIME_WRITES"
	envSealDomainSourceRecipient   = "FAAS_SEAL_DOMAIN_SOURCE_RECIPIENT_PATH"
	envSealDomainSourceWrites      = "FAAS_SEAL_DOMAIN_SOURCE_WRITES"
	envSealDomainBuildRecipient    = "FAAS_SEAL_DOMAIN_BUILD_RECIPIENT_PATH"
	envSealDomainBuildWrites       = "FAAS_SEAL_DOMAIN_BUILD_WRITES"
	envSealDomainEdgeRecipient     = "FAAS_SEAL_DOMAIN_EDGE_RECIPIENT_PATH"
	envSealDomainEdgeWrites        = "FAAS_SEAL_DOMAIN_EDGE_WRITES"
	envSealDomainAlertingRecipient = "FAAS_SEAL_DOMAIN_ALERTING_RECIPIENT_PATH"
	envSealDomainAlertingWrites    = "FAAS_SEAL_DOMAIN_ALERTING_WRITES"
	envSealDomainStorageRecipient  = "FAAS_SEAL_DOMAIN_STORAGE_RECIPIENT_PATH"
	envSealDomainStorageWrites     = "FAAS_SEAL_DOMAIN_STORAGE_WRITES"
	envSealDomainDeliveryRecipient = "FAAS_SEAL_DOMAIN_DELIVERY_RECIPIENT_PATH"
	envSealDomainDeliveryWrites    = "FAAS_SEAL_DOMAIN_DELIVERY_WRITES"
	// The consumer domain (ADR-20261206150000) is sealed to its recipient
	// alone: no fleet copy, so no write mode.
	envSealDomainConsumerRecipient = "FAAS_SEAL_DOMAIN_CONSUMER_RECIPIENT_PATH"
	// apid reads the account domain itself, so it holds the identity, not
	// a recipient file: the recipient is the identity's.
	envSealDomainAccountIdentity = "FAAS_SEAL_DOMAIN_ACCOUNT_IDENTITY_PATH"
	envSealDomainAccountWrites   = "FAAS_SEAL_DOMAIN_ACCOUNT_WRITES"
	// envRuntimeSecretBinding turns on account-bound runtime envelopes
	// (ADR-20261023173624): off (the default) or account. Unit
	// configuration, like the write modes: a database writer must not be
	// able to switch the binding off.
	envRuntimeSecretBinding = "FAAS_RUNTIME_SECRET_BINDING"
)

// runtimeSecretsBound seals new runtime secrets bound to their account. Only
// after every reader runs a release that checks bindings and the previous
// release has left the rollback window: an older reader refuses them.
var runtimeSecretsBound bool

// runtimeSecretBinding is the binding a runtime secret of accountID is
// sealed with: the account once binding is on, none before. An empty
// accountID with binding on fails the seal rather than writing it unbound.
func runtimeSecretBinding(accountID string) secretbox.Binding {
	if !runtimeSecretsBound {
		return secretbox.Binding{}
	}
	return secretbox.Binding{AccountID: accountID}
}

func loadRuntimeSecretBinding(getenv func(string) string) (bool, error) {
	switch v := getenv(envRuntimeSecretBinding); v {
	case "", "off":
		return false, nil
	case "account":
		return true, nil
	default:
		return false, fmt.Errorf("apid: %s=%q is not one of off, account", envRuntimeSecretBinding, v)
	}
}

// outboundDomainRecipient is the outbound domain's recipient once the
// seal_domains role stages it; nil until then.
var outboundDomainRecipient func() *agekey.Recipient

// outboundWriteMode picks the recipients of new outbound credentials.
var outboundWriteMode sealdomain.WriteMode

// sourceDomainRecipient is the source domain's recipient once the
// seal_domains role stages it; nil until then.
var sourceDomainRecipient func() *agekey.Recipient

// sourceWriteMode picks the recipients of a GitHub webhook secret's sealed
// copy. githubd, which opens it, seals install tokens under the same mode.
var sourceWriteMode sealdomain.WriteMode

// buildDomainRecipient is the build domain's recipient once the
// seal_domains role stages it; nil until then.
var buildDomainRecipient func() *agekey.Recipient

// buildWriteMode picks the recipients of app and job private-registry
// passwords, which imaged opens.
var buildWriteMode sealdomain.WriteMode

// edgeDomainRecipient is the edge domain's recipient once the seal_domains
// role stages it; nil until then.
var edgeDomainRecipient func() *agekey.Recipient

// edgeWriteMode picks the recipients of app basic-auth credentials and log
// drain authentication headers, which gatewayd-internal opens.
var edgeWriteMode sealdomain.WriteMode

// alertingDomainRecipient is the alerting domain's recipient once the
// seal_domains role stages it; nil until then.
var alertingDomainRecipient func() *agekey.Recipient

// alertingWriteMode picks the recipients of alert rule webhook secrets,
// notification channel destinations and MCP readiness provider keys, which
// meterd opens.
var alertingWriteMode sealdomain.WriteMode

// storageDomainRecipient is the storage domain's recipient once the
// seal_domains role stages it; nil until then.
var storageDomainRecipient func() *agekey.Recipient

// storageWriteMode picks the recipients of Gregale S3 secret access keys,
// which s3-gatewayd opens.
var storageWriteMode sealdomain.WriteMode

// deliveryDomainRecipient is the delivery domain's recipient once the
// seal_domains role stages it; nil until then.
var deliveryDomainRecipient func() *agekey.Recipient

// deliveryWriteMode picks the recipients of app webhook signing secrets,
// commit-source connections and execution payloads, which schedd opens.
var deliveryWriteMode sealdomain.WriteMode

// accountDomainIdentities are the account domain's identity and its
// previous twin once the seal_domains role stages them; nil until then.
// apid is the account domain's reader: it opens MFA secrets, inbound
// webhook signing secrets, billing connection keys, managed workflow plans,
// PagerDuty acknowledgement secrets, GitLab, Slack and Linear credentials,
// product email values and managed realtime credentials with them.
var accountDomainIdentities []*agekey.Identity

// accountWriteMode picks the recipients of account values.
var accountWriteMode sealdomain.WriteMode

// runtimeDomainRecipient is the runtime domain's recipient once the
// seal_domains role stages it; nil until then.
var runtimeDomainRecipient func() *agekey.Recipient

// runtimeWriteMode is fleet (the default) or domain. Runtime secrets are
// sealed to one recipient: their writers span several packages that take
// one, and sealing to the domain and the fleet would protect nothing while
// the fleet identity can still open every row.
var runtimeWriteMode sealdomain.WriteMode

// loadSealDomains reads each wired domain's recipient and write mode. A
// mode that needs a recipient that is not staged, or a domain and fleet
// recipient of different kinds (ADR-20261203090749 §2), fails the boot
// rather than the first customer write.
func loadSealDomains(getenv func(string) string, log *slog.Logger) error {
	var err error
	if outboundDomainRecipient, outboundWriteMode, err = loadDomainWriter(getenv, envSealDomainOutboundRecipient, envSealDomainOutboundWrites); err != nil {
		return err
	}
	recipients, err := outboundCredentialRecipients()
	if bootErr := sealdomain.BootError(outboundWriteMode, err); bootErr != nil {
		return fmt.Errorf("apid: outbound seal domain: %w", bootErr)
	}
	log.Info("outbound seal domain", "write_mode", string(outboundWriteMode), "domain_recipient_staged", outboundDomainRecipient != nil, "recipients", len(recipients))

	if sourceDomainRecipient, sourceWriteMode, err = loadDomainWriter(getenv, envSealDomainSourceRecipient, envSealDomainSourceWrites); err != nil {
		return err
	}
	sourceRecipients, err := githubWebhookSecretRecipients()
	if bootErr := sealdomain.BootError(sourceWriteMode, err); bootErr != nil {
		return fmt.Errorf("apid: source seal domain: %w", bootErr)
	}
	log.Info("source seal domain", "write_mode", string(sourceWriteMode), "domain_recipient_staged", sourceDomainRecipient != nil, "recipients", len(sourceRecipients))

	if buildDomainRecipient, buildWriteMode, err = loadDomainWriter(getenv, envSealDomainBuildRecipient, envSealDomainBuildWrites); err != nil {
		return err
	}
	buildRecipients, err := registryCredentialRecipients()
	if bootErr := sealdomain.BootError(buildWriteMode, err); bootErr != nil {
		return fmt.Errorf("apid: build seal domain: %w", bootErr)
	}
	log.Info("build seal domain", "write_mode", string(buildWriteMode), "domain_recipient_staged", buildDomainRecipient != nil, "recipients", len(buildRecipients))

	if edgeDomainRecipient, edgeWriteMode, err = loadDomainWriter(getenv, envSealDomainEdgeRecipient, envSealDomainEdgeWrites); err != nil {
		return err
	}
	edgeRecipients, err := edgeCredentialRecipients()
	if bootErr := sealdomain.BootError(edgeWriteMode, err); bootErr != nil {
		return fmt.Errorf("apid: edge seal domain: %w", bootErr)
	}
	log.Info("edge seal domain", "write_mode", string(edgeWriteMode), "domain_recipient_staged", edgeDomainRecipient != nil, "recipients", len(edgeRecipients))

	if alertingDomainRecipient, alertingWriteMode, err = loadDomainWriter(getenv, envSealDomainAlertingRecipient, envSealDomainAlertingWrites); err != nil {
		return err
	}
	alertingRecipients, err := alertingCredentialRecipients()
	if bootErr := sealdomain.BootError(alertingWriteMode, err); bootErr != nil {
		return fmt.Errorf("apid: alerting seal domain: %w", bootErr)
	}
	log.Info("alerting seal domain", "write_mode", string(alertingWriteMode), "domain_recipient_staged", alertingDomainRecipient != nil, "recipients", len(alertingRecipients))

	if storageDomainRecipient, storageWriteMode, err = loadDomainWriter(getenv, envSealDomainStorageRecipient, envSealDomainStorageWrites); err != nil {
		return err
	}
	storageRecipients, _, err := storageCredentialRecipients()
	if bootErr := sealdomain.BootError(storageWriteMode, err); bootErr != nil {
		return fmt.Errorf("apid: storage seal domain: %w", bootErr)
	}
	log.Info("storage seal domain", "write_mode", string(storageWriteMode), "domain_recipient_staged", storageDomainRecipient != nil, "recipients", len(storageRecipients))

	if deliveryDomainRecipient, deliveryWriteMode, err = loadDomainWriter(getenv, envSealDomainDeliveryRecipient, envSealDomainDeliveryWrites); err != nil {
		return err
	}
	deliveryRecipients, err := deliveryValueRecipients()
	if bootErr := sealdomain.BootError(deliveryWriteMode, err); bootErr != nil {
		return fmt.Errorf("apid: delivery seal domain: %w", bootErr)
	}
	log.Info("delivery seal domain", "write_mode", string(deliveryWriteMode), "domain_recipient_staged", deliveryDomainRecipient != nil, "recipients", len(deliveryRecipients))

	if err := loadAccountDomain(getenv, log); err != nil {
		return err
	}
	if err := loadConsumerSealDomain(getenv, log); err != nil {
		return err
	}
	return loadRuntimeSealDomain(getenv, log)
}

// consumerDomainRecipient is the consumer domain's recipient once the
// seal_domains role stages it; nil until then, and apid refuses to store
// consumer credentials.
var consumerDomainRecipient *age.X25519Recipient

func consumerRecipient() *age.X25519Recipient { return consumerDomainRecipient }

func loadConsumerSealDomain(getenv func(string) string, log *slog.Logger) error {
	consumerDomainRecipient = nil
	if path := getenv(envSealDomainConsumerRecipient); path != "" {
		r, err := secretbox.LoadRecipient(path)
		if err != nil {
			return fmt.Errorf("apid: load seal domain recipient %q: %w", path, err)
		}
		consumerDomainRecipient = r
	}
	log.Info("consumer seal domain", "domain_recipient_staged", consumerDomainRecipient != nil)
	return nil
}

// loadRuntimeSealDomain reads who runtime secrets are sealed to and whether
// they are bound to their account. Every apid process that seals runtime
// secrets loads it, the clone worker included: one that skipped it would
// seal to the fleet key, unbound, after the rollout moved on.
func loadRuntimeSealDomain(getenv func(string) string, log *slog.Logger) error {
	var err error
	if runtimeDomainRecipient, runtimeWriteMode, err = loadDomainWriter(getenv, envSealDomainRuntimeRecipient, envSealDomainRuntimeWrites); err != nil {
		return err
	}
	switch runtimeWriteMode {
	case sealdomain.WriteDual:
		return fmt.Errorf("apid: %s: runtime secrets are sealed to one recipient; use fleet or domain", envSealDomainRuntimeWrites)
	case sealdomain.WriteDomain:
		if runtimeDomainRecipient == nil {
			return fmt.Errorf("apid: %s=domain needs %s", envSealDomainRuntimeWrites, envSealDomainRuntimeRecipient)
		}
	}
	if err := checkRuntimeRecipient(); err != nil {
		return err
	}
	if runtimeSecretsBound, err = loadRuntimeSecretBinding(getenv); err != nil {
		return err
	}
	log.Info("runtime seal domain", "write_mode", string(runtimeWriteMode), "domain_recipient_staged", runtimeDomainRecipient != nil, "account_binding", runtimeSecretsBound)
	return nil
}

func loadDomainWriter(getenv func(string) string, recipientEnv, writesEnv string) (func() *agekey.Recipient, sealdomain.WriteMode, error) {
	mode, err := sealdomain.ParseWriteMode(getenv(writesEnv))
	if err != nil {
		return nil, "", fmt.Errorf("apid: %s: %w", writesEnv, err)
	}
	path := getenv(recipientEnv)
	if path == "" {
		return nil, mode, nil
	}
	r, err := secretbox.LoadRecipient(path)
	if err != nil {
		return nil, "", fmt.Errorf("apid: load seal domain recipient %q: %w", path, err)
	}
	return func() *agekey.Recipient { return r }, mode, nil
}

// outboundCredentialRecipients returns who new outbound credentials are
// sealed to: the fleet recipient alone until the domain is staged, then the
// domain and the fleet recipient, then the domain alone.
func outboundCredentialRecipients() ([]*agekey.Recipient, error) {
	return sealdomain.Recipients(outboundWriteMode, recipientOrNil(outboundDomainRecipient), recipientOrNil(outboundCredentialRecipient))
}

// githubWebhookSecretRecipients returns who a GitHub webhook secret's sealed
// copy is sealed to: the fleet recipient alone until the source domain is
// staged, then the domain and the fleet recipient, then the domain alone.
func githubWebhookSecretRecipients() ([]*agekey.Recipient, error) {
	return sealdomain.Recipients(sourceWriteMode, recipientOrNil(sourceDomainRecipient), hostSecretRecipient())
}

// registryCredentialRecipients returns who an app or job private-registry
// password is sealed to: the fleet recipient alone until the build domain is
// staged, then the domain and the fleet recipient, then the domain alone.
func registryCredentialRecipients() ([]*agekey.Recipient, error) {
	return sealdomain.Recipients(buildWriteMode, recipientOrNil(buildDomainRecipient), hostSecretRecipient())
}

// edgeCredentialRecipients returns who an app's basic-auth credential or a
// log drain's authentication header is sealed to: the fleet recipient alone
// until the edge domain is staged, then the domain and the fleet recipient,
// then the domain alone.
func edgeCredentialRecipients() ([]*agekey.Recipient, error) {
	return sealdomain.Recipients(edgeWriteMode, recipientOrNil(edgeDomainRecipient), hostSecretRecipient())
}

// alertingCredentialRecipients returns who an alert rule's webhook secret, a
// notification channel's destination or an MCP readiness provider key is
// sealed to: the fleet recipient alone until the alerting domain is staged,
// then the domain and the fleet recipient, then the domain alone. apid sends
// a test it cannot open through meterd (alert_test_relay.go).
func alertingCredentialRecipients() ([]*agekey.Recipient, error) {
	return sealdomain.Recipients(alertingWriteMode, recipientOrNil(alertingDomainRecipient), hostSecretRecipient())
}

// storageCredentialRecipients returns who a Gregale S3 secret access key is
// sealed to (the fleet recipient alone until the storage domain is staged,
// then the domain and the fleet recipient, then the domain alone) and the
// key id to store with it. s3-gatewayd's startup rekey re-seals a row whose
// key id is not its current key, so the id stays the fleet recipient while
// the value opens with it, and becomes the domain's once only the domain
// opens it.
func storageCredentialRecipients() ([]*agekey.Recipient, string, error) {
	fleet := hostSecretRecipient()
	recipients, err := sealdomain.Recipients(storageWriteMode, recipientOrNil(storageDomainRecipient), fleet)
	if err != nil {
		return nil, "", err
	}
	return recipients, sealdomain.KeyID(recipients, fleet), nil
}

// deliveryValueRecipients returns who an app webhook signing secret is sealed
// to: the fleet recipient alone until the delivery domain is staged, then
// the domain and the fleet recipient, then the domain alone.
func deliveryValueRecipients() ([]*agekey.Recipient, error) {
	return sealdomain.Recipients(deliveryWriteMode, recipientOrNil(deliveryDomainRecipient), hostSecretRecipient())
}

// triggerConfigRecipients returns who a trigger config's credentials are
// sealed to, as deliveryValueRecipients. The release that taught schedd to
// open trigger configs with the delivery identity sealed them to the fleet
// recipient too even in domain mode; every schedd now opens them with the
// domain, so domain mode seals to the domain alone and the delivery
// re-seal moves the stored ones (ADR 20261022111812).
func triggerConfigRecipients() ([]*agekey.Recipient, error) {
	return deliveryValueRecipients()
}

// commitConnectionRecipients is deliveryValueRecipients for a commit
// source's database connection. Its fleet recipient must be the shared one
// (FAAS_FLEET_AGE_RECIPIENT_PATH), never a host's own: schedd on any node
// opens it.
func commitConnectionRecipients() ([]*agekey.Recipient, error) {
	return sealdomain.Recipients(deliveryWriteMode, recipientOrNil(deliveryDomainRecipient), recipientOrNil(outboundCredentialRecipient))
}

// executionPayloadRecipients returns who an execution payload is sealed to,
// as deliveryValueRecipients does, and the key id stored beside it. schedd
// opens a payload only with the identity its key id names, so the id stays
// the fleet recipient while the payload opens with it, and becomes the
// domain's once only the domain opens it.
func executionPayloadRecipients() ([]*agekey.Recipient, string, error) {
	fleet := hostSecretRecipient()
	recipients, err := sealdomain.Recipients(deliveryWriteMode, recipientOrNil(deliveryDomainRecipient), fleet)
	if err != nil {
		return nil, "", err
	}
	return recipients, sealdomain.KeyID(recipients, fleet), nil
}

// loadAccountDomain loads the account identity and write mode. A configured
// identity that does not load, or domain mode without one, fails the boot.
func loadAccountDomain(getenv func(string) string, log *slog.Logger) error {
	mode, err := sealdomain.ParseWriteMode(getenv(envSealDomainAccountWrites))
	if err != nil {
		return fmt.Errorf("apid: %s: %w", envSealDomainAccountWrites, err)
	}
	var ids []*agekey.Identity
	if path := getenv(envSealDomainAccountIdentity); path != "" {
		if ids, err = sealdomain.LoadReaderIdentities(path); err != nil {
			return fmt.Errorf("apid: load account seal-domain identity: %w", err)
		}
	}
	if mode == sealdomain.WriteDomain && len(ids) == 0 {
		return fmt.Errorf("apid: %s=domain needs %s", envSealDomainAccountWrites, envSealDomainAccountIdentity)
	}
	accountDomainIdentities, accountWriteMode = ids, mode
	log.Info("account seal domain", "write_mode", string(mode), "domain_identity", len(ids) > 0)
	return nil
}

// checkAccountRecipients fails the boot when account values could not be
// sealed, rather than every account write. Most account writers seal beside
// the host secret recipient: it gets BootError's full check, as the other
// domains' writers do. MFA, product email and statement invoices seal beside
// the fleet identity's recipient, which is nil without that identity (those
// features answer 503 then): it fails the boot only on a kind error. Run it
// after loadSealDomains and the fleet identity load.
func checkAccountRecipients() error {
	_, err := accountRecipients(hostSecretRecipient())
	if bootErr := sealdomain.BootError(accountWriteMode, err); bootErr != nil {
		return fmt.Errorf("apid: account seal domain: %w", bootErr)
	}
	if mfaRecipient != nil {
		if _, err := accountRecipients(mfaRecipient()); sealdomain.IsKindError(err) {
			return fmt.Errorf("apid: account seal domain, fleet identity recipient: %w", err)
		}
	}
	return nil
}

// accountServiceRecipients is accountRecipients(hostSecretRecipient()) for a
// service that treats no recipients as unconfigured and reports that itself.
// checkAccountRecipients has failed the boot on every other error, so the
// only one dropped here is that no recipient is staged.
func accountServiceRecipients() []*agekey.Recipient {
	recipients, err := accountRecipients(hostSecretRecipient())
	if err != nil {
		return nil
	}
	return recipients
}

// accountDomainRecipient is the current account identity's recipient, nil
// until the domain is staged.
func accountDomainRecipient() *agekey.Recipient {
	if len(accountDomainIdentities) == 0 {
		return nil
	}
	return accountDomainIdentities[0].Recipient()
}

// accountRecipients returns who an account value is sealed to: legacy (the
// recipient the value's writer sealed to before the domain) alone until the
// domain is staged, then the domain and legacy, then the domain alone.
func accountRecipients(legacy *agekey.Recipient) ([]*agekey.Recipient, error) {
	return sealdomain.Recipients(accountWriteMode, accountDomainRecipient(), legacy)
}

// accountIdentities opens account values: the account domain first, then
// the fleet and host identities for values sealed before the domain. It is
// for opening only; the fleet identity stays first in mfaIdentities, which
// other domains' writers derive their current recipient from.
func accountIdentities() []*agekey.Identity {
	var legacy []*agekey.Identity
	if mfaIdentities != nil {
		legacy = mfaIdentities()
	}
	if len(legacy) == 0 && mfaIdentity != nil {
		if id := mfaIdentity(); id != nil {
			legacy = []*agekey.Identity{id}
		}
	}
	return accountIdentitiesWith(legacy)
}

// accountIdentitiesWith is accountIdentities for a reader that has its own
// legacy identities: the account domain first, then legacy, each once.
func accountIdentitiesWith(legacy []*agekey.Identity) []*agekey.Identity {
	out := make([]*agekey.Identity, 0, len(accountDomainIdentities)+len(legacy))
	seen := map[string]bool{}
	for _, id := range append(append([]*agekey.Identity(nil), accountDomainIdentities...), legacy...) {
		if id == nil || seen[id.Recipient().String()] {
			continue
		}
		seen[id.Recipient().String()] = true
		out = append(out, id)
	}
	return out
}

// workflowPlanRecipients returns who a managed workflow's plan is sealed to,
// as accountRecipients does, and the key id stored beside it. apid's
// workflow worker opens a plan only with the identity its key id names, so
// the id stays the fleet recipient while the plan opens with it, and becomes
// the domain's once only the domain opens it.
func workflowPlanRecipients() ([]*agekey.Recipient, string, error) {
	legacy := hostSecretRecipient()
	recipients, err := accountRecipients(legacy)
	if err != nil {
		return nil, "", err
	}
	return recipients, sealdomain.KeyID(recipients, legacy), nil
}

// holdsIdentityFor reports whether ids holds the identity of recipient kid.
func holdsIdentityFor(ids []*agekey.Identity, kid string) bool {
	for _, id := range ids {
		if id != nil && id.Recipient().String() == kid {
			return true
		}
	}
	return false
}

// cloneSealRecipient is who project environment clone values are sealed to
// (ADR 20261022111812). They take one recipient, recorded as each row's
// key_id: clone records bind each other by ciphertext hash and open only
// with the identity their key id names, so they are never re-sealed in
// place. The fleet recipient until the account domain is domain-only, the
// domain's after; rows sealed before stay on the fleet key until their
// clone finishes.
func cloneSealRecipient() *agekey.Recipient {
	if accountWriteMode == sealdomain.WriteDomain {
		return accountDomainRecipient()
	}
	return hostSecretRecipient()
}

// accountIdentitiesFor is accountIdentities for a handler that takes the
// request context.
func accountIdentitiesFor(context.Context) []*agekey.Identity { return accountIdentities() }

// runtimeSecretRecipient is who app, project, release and binding secrets,
// which vmmd opens at wake, are sealed to: the runtime domain in domain
// mode, the fleet recipient otherwise. Each row's kid records which.
func runtimeSecretRecipient() *agekey.Recipient {
	if runtimeWriteMode == sealdomain.WriteDomain {
		return recipientOrNil(runtimeDomainRecipient)
	}
	return hostSecretRecipient()
}

// checkRuntimeRecipient fails the boot when runtimeSecretRecipient is one
// secretbox cannot seal to (ADR-20261203090749 §2), rather than every
// runtime secret write. Runtime writers seal to that one recipient through
// secretbox, never through sealdomain.Recipients, so the other domains'
// BootError check does not reach them. A missing fleet recipient is not an
// error here: secret writes answer 503 then. Run it after the fleet
// recipient is loaded.
func checkRuntimeRecipient() error {
	mode := sealdomain.WriteFleet
	if runtimeWriteMode == sealdomain.WriteDomain {
		mode = sealdomain.WriteDomain
	}
	if _, err := sealdomain.Recipients(mode, recipientOrNil(runtimeDomainRecipient), hostSecretRecipient()); sealdomain.IsKindError(err) {
		return fmt.Errorf("apid: runtime seal domain: %w", err)
	}
	return nil
}

// errRuntimeSealDomainOwnsRekey stops apid's rekey runner once runtime
// secrets are sealed to the domain: apid cannot open those rows, and
// re-sealing the rest to the fleet would undo the domain. The re-seal runs
// as gregalectl seal-domain migrate --domain runtime.
var errRuntimeSealDomainOwnsRekey = errors.New("runtime secrets are sealed to the runtime seal domain; re-seal them with gregalectl seal-domain migrate --domain runtime")

func runtimeSealDomainBlocksRekey() error {
	if runtimeWriteMode == sealdomain.WriteDomain {
		return errRuntimeSealDomainOwnsRekey
	}
	return nil
}

func recipientOrNil(f func() *agekey.Recipient) *agekey.Recipient {
	if f == nil {
		return nil
	}
	return f()
}
