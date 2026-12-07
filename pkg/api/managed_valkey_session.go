package api

// CreateRedisSessionRequest is POST /v1/redis/{name}/sessions, the session
// `gregale redis connect` opens (ADR-20261116192126 amendment 6). The
// session runs as an interactive task of an app bound to the cache.
type CreateRedisSessionRequest struct {
	// App picks the bound app that carries the session; empty picks the
	// first app bound for the environment.
	App string `json:"app,omitempty"`
	// Environment is the project environment whose binding to use; empty
	// means production.
	Environment string `json:"environment,omitempty"`
	// ReadOnly asks for a session that may send read commands only. A
	// caller without deploy:write always gets one.
	ReadOnly bool `json:"read_only,omitempty"`
}

// RedisSessionResponse names the session's carrier and returns its task,
// with the one-time attach credential. The task runs the port-forward
// built-in to Address.
type RedisSessionResponse struct {
	Cache       string          `json:"cache"`
	App         string          `json:"app"`
	Environment string          `json:"environment,omitempty"`
	ReadOnly    bool            `json:"read_only"`
	Address     string          `json:"address"`
	Task        AppTaskResponse `json:"task"`
}
