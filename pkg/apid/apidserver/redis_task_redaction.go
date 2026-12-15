package apidserver

import (
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// redactRedisTaskForReader hides a `gregale redis exec` task's arguments and
// reply from a caller that could not have run it. The arguments carry the
// values written and the reply the values read, so they are cache data: an
// apps:read key saw every value any exec wrote or read (prod hunt
// 2026-12-05). The reader keeps the command name, status and exit code.
// Callers with deploy:write (or a session, or admin) see everything.
func redactRedisTaskForReader(r *http.Request, resp *api.AppTaskResponse) {
	if !api.IsAppTaskRedisCommand(resp.Command) || redisTaskReaderMaySeeData(r) {
		return
	}
	if len(resp.Command) > 3 {
		resp.Command = resp.Command[:3]
	}
	if len(resp.Command) == 3 {
		resp.Command[2] = strings.ToUpper(resp.Command[2])
	}
	resp.StdoutTail, resp.StderrTail = "", ""
	if resp.Failure != nil {
		// A Redis error reply can quote the key or value it refused.
		resp.Failure = &api.AppTaskFailure{Code: resp.Failure.Code, Message: "the Redis reply is shown only to keys with deploy:write"}
	}
}

// redisTaskReaderMaySeeData reports whether the request's principal may run
// redis exec itself: a session, or a key with admin or deploy:write.
func redisTaskReaderMaySeeData(r *http.Request) bool {
	p, ok := principalFrom(r)
	if !ok {
		return false
	}
	return principalHasScope(p, api.ScopesDeployWriteSurface)
}
