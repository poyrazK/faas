// adr: 20261218082208

package api

// SecretSyncTokenNamespace labels a secret sync's provider token sealed as
// an account value (ADR 20261022111812); apid opens it only to read the
// provider.
const SecretSyncTokenNamespace = "secret-sync-token"

// SecretSyncWebhookSecretNamespace labels a sync's provider webhook signing
// secret sealed as an account value.
const SecretSyncWebhookSecretNamespace = "secret-sync-webhook-secret"

// SecretSyncWebhookSecretMaxBytes caps a webhook signing secret.
const SecretSyncWebhookSecretMaxBytes = 256

// SecretSyncTokenMaxBytes caps a provider token before sealing; a Doppler
// service token or 1Password service account token is far smaller.
const SecretSyncTokenMaxBytes = 2048

// SecretSync interval bounds (ADR-20261218082208 §8). The interval is hot
// config between the floor and the ceiling.
const (
	SecretSyncIntervalMinSeconds     = 300
	SecretSyncIntervalMaxSeconds     = 3600
	SecretSyncIntervalDefaultSeconds = 300
)
