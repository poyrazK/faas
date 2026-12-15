package api

// project_registry_credentials.go carries the registry credentials
// `gregale deploy --docker-config` read for a Compose project's image
// services (ADR-20261205140000). The scan uses them only to check that every
// image can be pulled; the apply also stores them on the project.

import (
	"context"
	"encoding/json"
	"mime/multipart"
)

// ProjectRegistryCredentialsField is the multipart field that carries them on
// a project scan and apply.
const ProjectRegistryCredentialsField = "registry_credentials"

// MaxProjectRegistryCredentialsBytes bounds the field: at most
// MaxDeployRegistryCredentials entries of a host, a username and a password.
const MaxProjectRegistryCredentialsBytes = 64 << 10

// MaxDeployRegistryCredentials bounds the credentials one deploy sends; the
// plan's RegistryCredentialMax bounds what the project keeps.
const MaxDeployRegistryCredentials = 8

type projectRegistryCredentialsContextKey struct{}

// ContextWithProjectRegistryCredentials makes the next project scan or apply
// send these credentials. Each Registry is "https://<host>" as the registry
// credential routes take it.
func ContextWithProjectRegistryCredentials(ctx context.Context, creds []PutAppRegistryCredentialRequest) context.Context {
	if len(creds) == 0 {
		return ctx
	}
	return context.WithValue(ctx, projectRegistryCredentialsContextKey{}, append([]PutAppRegistryCredentialRequest(nil), creds...))
}

func writeProjectRegistryCredentials(ctx context.Context, w *multipart.Writer) error {
	creds, _ := ctx.Value(projectRegistryCredentialsContextKey{}).([]PutAppRegistryCredentialRequest)
	if len(creds) == 0 {
		return nil
	}
	raw, err := json.Marshal(creds)
	if err != nil {
		return err
	}
	return w.WriteField(ProjectRegistryCredentialsField, string(raw))
}
