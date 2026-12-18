// adr: 20261218082208

package api

// SecretSyncTokenNamespacePrefix labels a secret sync's provider token
// sealed as an account value (ADR 20261022111812); the owning account's ID
// follows, so a token copied to another owner's sync does not open there.
const SecretSyncTokenNamespacePrefix = "secret-sync-token:"

// SecretSyncWebhookSecretNamespacePrefix labels a sync's provider webhook
// signing secret sealed as an account value, followed by the owner's ID.
const SecretSyncWebhookSecretNamespacePrefix = "secret-sync-webhook-secret:"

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
