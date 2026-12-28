# Gregale automatic issue capture for Python (ADR-20261223211542).
#
# guest-init puts this directory on PYTHONPATH when the app has automatic
# issue capture on. It notes the exceptions Starlette/FastAPI, Flask, Django
# and Django REST framework hand to their own error paths, and writes one
# event to the spool directory when that request ends in a 5xx, or when the
# process or a thread dies from an uncaught exception. guest-init reads the
# spool and delivers the events: this file opens no socket, starts no thread
# and holds no credential.
#
# It must never write to stdout and never change what the app does, so every
# entry point swallows its own failures. Nothing here may put a real URL,
# query string, header, body or parameter value into an event: routes are
# patterns, breadcrumbs are host and status.
import os
import sys


def _chain_customer_sitecustomize():
    # Python imports only the first sitecustomize on sys.path. Run the next
    # one after this directory, so an application's hook, or another platform
    # preload, still runs exactly once.
    import importlib.machinery
    import importlib.util

    here = os.path.realpath(os.path.dirname(__file__))
    resolved = [os.path.realpath(p or os.getcwd()) for p in sys.path]
    start = resolved.index(here) + 1 if here in resolved else 0
    paths = [p for p, r in zip(sys.path[start:], resolved[start:]) if r != here]
    spec = importlib.machinery.PathFinder.find_spec("sitecustomize", paths)
    if spec is None or spec.origin is None:
        return
    customer = importlib.util.spec_from_file_location("_gregale_issues_next_sitecustomize", spec.origin)
    if customer is None or customer.loader is None:
        return
    module = importlib.util.module_from_spec(customer)
    sys.modules[customer.name] = module
    customer.loader.exec_module(module)


def _gregale_issue_capture():
    spool = os.environ.get("GREGALE_ISSUE_SPOOL")
    if os.environ.get("GREGALE_ISSUE_CAPTURE") != "1" or not spool:
        return
    import contextvars
    import functools
    import time

    max_event, max_evidence = 65536, 61440
    max_frames, max_causes, max_crumbs = 32, 8, 16
    # One process may write a burst of 30 events and then one every two
    # seconds. The plan's per-app limit is enforced by the control plane.
    burst, refill_seconds = 30, 2.0
    limiter = {"tokens": burst, "at": time.time(), "sequence": 0}
    current = contextvars.ContextVar("gregale_issue_request", default=None)
    # The SDK sets this on an exception it reports itself.
    claimed = "__gregale_issue_reported__"

    class Request:
        __slots__ = ("request_id", "trace_id", "status", "route", "crumbs", "dropped", "error", "tb", "always", "done", "reported", "app")

        def __init__(self, header):
            self.request_id = header("x-faas-request-id")
            self.trace_id = _trace_id(header)
            self.status = 0
            self.route = ""
            self.crumbs = []
            self.dropped = 0
            self.error = self.tb = self.reported = self.app = None
            self.always = self.done = False

    def _trace_id(header):
        parts = header("traceparent").split("-")
        value = parts[1] if len(parts) >= 4 else header("x-gregale-trace-id").lower()
        if len(value) == 32 and not set(value) - set("0123456789abcdef") and set(value) != {"0"}:
            return value
        return ""

    def quietly(fn):
        @functools.wraps(fn)
        def guarded(*args, **kwargs):
            try:
                return fn(*args, **kwargs)
            except Exception:  # noqa: BLE001 - capture must never reach the app
                return None

        return guarded

    def bounded(value, limit):
        return value.encode("utf-8", "replace")[:limit].decode("utf-8", "ignore")

    def now():
        from datetime import datetime, timezone

        return datetime.now(timezone.utc).isoformat(timespec="microseconds")

    def summaries(tb):
        # A negative limit keeps the innermost calls of a deep recursion.
        import traceback

        return [f for f in traceback.extract_tb(tb, limit=-2 * max_frames) if f.filename != __file__][-max_frames:]

    # The same shapes as the Python SDK, so an automatic event and an SDK
    # event for one failure get the same fingerprint.
    def frames(stack):
        return [
            {
                "file": bounded(f.filename, 512),
                "function": bounded(f.name, 512),
                "line": f.lineno or 0,
                "in_app": "site-packages" not in f.filename,
            }
            for f in stack
        ]

    def describe(error):
        try:
            message = bounded(str(error), 2048)
        except Exception:  # noqa: BLE001 - a broken __str__
            message = ""
        kind = type(error)
        return bounded("%s.%s" % (kind.__module__, kind.__name__), 256), message

    def causes(error, event):
        import builtins

        group = getattr(builtins, "BaseExceptionGroup", ())
        event["causes"] = found = []
        seen = {id(error)}
        while True:
            if group and isinstance(error, group):
                event["causes_incomplete"] = True
                return
            cause = error.__cause__
            if cause is None and not error.__suppress_context__:
                cause = error.__context__
            if cause is None:
                return
            if id(cause) in seen or len(found) == max_causes:
                event["causes_incomplete"] = True
                return
            seen.add(id(cause))
            kind, message = describe(cause)
            found.append({"exception_type": kind, "message": message, "frames": frames(summaries(cause.__traceback__)),
                          "frame_order": "oldest-first"})
            error = cause

    def build(error, tb, request, event_id):
        import json
        import traceback

        stack = summaries(tb)
        kind, message = describe(error)
        try:
            only = "".join(traceback.format_exception_only(type(error), error))
        except Exception:  # noqa: BLE001 - a broken __str__
            only = kind + "\n"
        event = {
            "event_id": event_id,
            "occurred_at": now(),
            "exception_type": kind,
            "message": message,
            "stack_trace": bounded(
                "Traceback (most recent call last):\n" + "".join(traceback.format_list(stack)) + only, 16384),
            "frames": frames(stack),
            "frame_order": "oldest-first",
            "grouping_strategy": "cause-chain-v1",
            "source_kind": "exception",
        }
        try:
            causes(error, event)
        except Exception:  # noqa: BLE001
            event["causes_incomplete"] = True

        def encoded():
            return json.dumps(event, ensure_ascii=False).encode("utf-8", "replace")

        while event["causes"] and len(encoded()) > max_evidence:
            event["causes"].pop()
            event["causes_incomplete"] = True
        if len(encoded()) > max_evidence:
            del event["stack_trace"]
        while len(event["frames"]) > 1 and len(encoded()) > max_evidence:
            event["frames"].pop(0)
        if request is not None:
            if request.request_id:
                event["request_id"] = bounded(request.request_id, 256)
            if request.trace_id:
                event["trace_id"] = request.trace_id
            if request.route:
                event["route"] = bounded(request.route, 256)
            if 400 <= request.status <= 599:
                event["http_status"] = request.status
            if request.crumbs:
                event["breadcrumbs"] = list(request.crumbs)
            if request.dropped:
                event["breadcrumbs_dropped"] = request.dropped
        while event.get("breadcrumbs") and len(encoded()) > max_event:
            event["breadcrumbs"].pop(0)
            event["breadcrumbs_dropped"] = event.get("breadcrumbs_dropped", 0) + 1
        return encoded()

    def take_token():
        # No lock: a fork while another thread held it would hang the child.
        # The worst a race does is let a few more events through.
        at = time.time()
        earned = int((at - limiter["at"]) / refill_seconds)
        if earned > 0 or at < limiter["at"]:
            limiter["tokens"] = min(burst, limiter["tokens"] + max(0, earned))
            limiter["at"] = at
        if limiter["tokens"] <= 0:
            return False
        limiter["tokens"] -= 1
        return True

    # The write is synchronous so an event survives the process dying right
    # after it. The spool is a small tmpfs that guest-init empties. Returns
    # the ID of the stored event, or None.
    @quietly
    def write(error, tb, request):
        import uuid

        if getattr(error, claimed, False) or not take_token():
            return None
        event_id = str(uuid.uuid4())
        body = build(error, tb, request, event_id)
        if len(body) > max_event:
            return None
        limiter["sequence"] += 1
        name = os.path.join(spool, "%d-%d-%s" % (os.getpid(), limiter["sequence"], os.urandom(6).hex()))
        fd = os.open(name + ".tmp", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        try:
            written = os.write(fd, body)
        except OSError:
            written = -1
        finally:
            os.close(fd)
        if written != len(body):
            os.unlink(name + ".tmp")
            return None
        os.rename(name + ".tmp", name + ".json")
        return event_id

    # note remembers the exception a framework is about to turn into a
    # response. The last one wins: it is the one behind the final status.
    # always marks one the framework itself declared unhandled.
    @quietly
    def note(error, route="", always=False):
        request = current.get()
        if request is None or request.done or type(error).__name__ == "ClientDisconnect":
            return
        if request.error is error:
            # Seen again further out: the first, innermost look is the one
            # with the failing route and the shortest traceback.
            request.always = request.always or always
            request.route = request.route or route or ""
            return
        request.error, request.tb = error, error.__traceback__
        request.route, request.always = route or "", always

    @quietly
    def begin(header):
        active = current.get()
        if active is not None and not active.done:
            return None  # a sub-application of a request already covered
        request = Request(header)
        return request, current.set(request)

    @quietly
    def finish(started):
        request, token = started
        request.done = True
        try:
            current.reset(token)
        except ValueError:
            pass  # finished in another context; the request is marked done
        if request.error is not None and (request.status >= 500 or request.always):
            request.reported = request.error
            write(request.error, request.tb, request)
        request.error = request.tb = None

    def crumb(host, status):
        request = current.get()
        if request is None or request.done or not host:
            return
        if len(request.crumbs) == max_crumbs:
            request.crumbs.pop(0)
            request.dropped += 1
        level = "error" if not status or status >= 500 else "warning" if status >= 400 else "info"
        request.crumbs.append({"occurred_at": now(), "category": "http", "level": level,
                               "message": bounded("%s %s" % (host, status or "failed"), 256)})

    crumb = quietly(crumb)

    # --- Uncaught exceptions. The previous hook still runs.

    previous_hook = sys.excepthook

    # The SDK's own exception hooks run first and call this. A crash is worth
    # two routes: the SDK sends its report under the ID of the event stored
    # here, and the control plane keeps whichever comes first.
    @quietly
    def store_fatal(error, tb):
        if not isinstance(error, Exception):
            return None
        event_id = write(error, tb, None)
        if event_id:
            setattr(error, claimed, True)  # not again from the hooks below
        return event_id

    sys._gregale_issue_store = store_fatal

    def excepthook(kind, error, tb):
        if error is not None and isinstance(error, Exception):
            write(error, tb, None)
        previous_hook(kind, error, tb)

    sys.excepthook = excepthook

    def patch_threading(module):
        previous = module.excepthook

        def thread_excepthook(args):
            if args.exc_value is not None and isinstance(args.exc_value, Exception):
                write(args.exc_value, args.exc_traceback, None)
            previous(args)

        module.excepthook = thread_excepthook

    # --- Starlette and FastAPI.

    def asgi_header(scope):
        headers = {}
        for name, value in scope.get("headers") or ():
            headers.setdefault(name.decode("latin-1").lower(), value.decode("latin-1"))
        return lambda name: headers.get(name, "")

    def starlette_route(scope):
        request = current.get()
        route, endpoint = scope.get("route"), scope.get("endpoint")

        def search(routes, prefix, depth):
            for candidate in routes or ():
                path = prefix + getattr(candidate, "path", "")
                if candidate is route or (route is None and endpoint is not None and getattr(candidate, "endpoint", None) is endpoint):
                    return path
                if depth < 8 and getattr(candidate, "endpoint", None) is None:
                    found = search(getattr(candidate, "routes", None), path, depth + 1)
                    if found:
                        return found
            return ""

        found = search(getattr(request.app if request else None, "routes", None), "", 0)
        return found or getattr(route, "path", "") or ""

    def noting_app(app):
        async def noting(scope, receive, send):
            try:
                await app(scope, receive, send)
            except Exception as error:
                if scope.get("type") == "http":
                    note(error, quietly(starlette_route)(scope))
                raise

        return noting

    def patch_starlette_handler(module):
        # Every exception a route or middleware raises passes here before a
        # registered handler can turn it into a response.
        wrap = module.wrap_app_handling_exceptions

        @functools.wraps(wrap)
        def wrap_with_issue_note(app, conn):
            return wrap(noting_app(app), conn)

        module.wrap_app_handling_exceptions = wrap_with_issue_note

    def patch_starlette_middleware(module):
        if hasattr(module, "wrap_app_handling_exceptions"):
            return  # covered by patch_starlette_handler
        cls = module.ExceptionMiddleware
        init = cls.__init__

        @functools.wraps(init)
        def init_with_issue_note(self, app, *args, **kwargs):
            init(self, noting_app(app), *args, **kwargs)

        cls.__init__ = init_with_issue_note

    def patch_starlette_app(module):
        cls = module.Starlette
        call = cls.__call__

        @functools.wraps(call)
        async def call_with_issue_context(self, scope, receive, send):
            started = begin(asgi_header(scope)) if scope.get("type") == "http" else None
            if started is None:
                return await call(self, scope, receive, send)
            request = started[0]
            request.app = self

            async def send_with_status(message):
                if message.get("type") == "http.response.start":
                    request.status = message.get("status") or 0
                await send(message)

            try:
                return await call(self, scope, receive, send_with_status)
            except Exception as error:
                note(error, quietly(starlette_route)(scope), True)
                raise
            finally:
                finish(started)

        cls.__call__ = call_with_issue_context

    # --- Flask.

    def wsgi_header(environ):
        return lambda name: environ.get("HTTP_" + name.upper().replace("-", "_"), "")

    def patch_flask(module):
        cls = module.Flask
        wsgi_app, user, unhandled = cls.wsgi_app, cls.handle_user_exception, cls.handle_exception

        def route():
            from flask import request

            return request.url_rule.rule if request.url_rule is not None else ""

        @functools.wraps(wsgi_app)
        def wsgi_app_with_issue_context(self, environ, start_response):
            started = begin(wsgi_header(environ))
            if started is None:
                return wsgi_app(self, environ, start_response)

            def start_with_status(status, *args, **kwargs):
                try:
                    started[0].status = int(str(status)[:3])
                except ValueError:
                    pass
                return start_response(status, *args, **kwargs)

            try:
                return wsgi_app(self, environ, start_with_status)
            except Exception as error:
                note(error, "", True)
                raise
            finally:
                finish(started)

        @functools.wraps(user)
        def user_with_issue_note(self, e, *args, **kwargs):
            note(e, quietly(route)())
            return user(self, e, *args, **kwargs)

        @functools.wraps(unhandled)
        def unhandled_with_issue_note(self, e, *args, **kwargs):
            note(e, quietly(route)())
            return unhandled(self, e, *args, **kwargs)

        cls.wsgi_app = wsgi_app_with_issue_context
        cls.handle_user_exception = user_with_issue_note
        cls.handle_exception = unhandled_with_issue_note

    # --- Django and Django REST framework.

    def django_route(request):
        match = getattr(request, "resolver_match", None)
        route = getattr(match, "route", "") or ""
        return route if route.startswith(("/", "^")) or not route else "/" + route

    def django_header(request):
        return lambda name: request.META.get("HTTP_" + name.upper().replace("-", "_"), "")

    def patch_django_errors(module):
        respond = module.response_for_exception

        @functools.wraps(respond)
        def respond_with_issue_note(request, exc):
            note(exc, quietly(django_route)(request))
            return respond(request, exc)

        module.response_for_exception = respond_with_issue_note

    def patch_django_handler(module):
        cls = module.BaseHandler
        respond, respond_async, recover = cls.get_response, cls.get_response_async, cls.process_exception_by_middleware

        @functools.wraps(respond)
        def get_response(self, request):
            started = begin(django_header(request))
            if started is None:
                return respond(self, request)
            try:
                response = respond(self, request)
                started[0].status = getattr(response, "status_code", 0)
                return response
            except Exception as error:
                note(error, quietly(django_route)(request), True)
                raise
            finally:
                finish(started)

        @functools.wraps(respond_async)
        async def get_response_async(self, request):
            started = begin(django_header(request))
            if started is None:
                return await respond_async(self, request)
            try:
                response = await respond_async(self, request)
                started[0].status = getattr(response, "status_code", 0)
                return response
            except Exception as error:
                note(error, quietly(django_route)(request), True)
                raise
            finally:
                finish(started)

        @functools.wraps(recover)
        def process_exception_by_middleware(self, exception, request):
            note(exception, quietly(django_route)(request))
            return recover(self, exception, request)

        cls.get_response = get_response
        cls.get_response_async = get_response_async
        cls.process_exception_by_middleware = process_exception_by_middleware

    def patch_rest_framework(module):
        cls = module.APIView
        handle = cls.handle_exception

        @functools.wraps(handle)
        def handle_with_issue_note(self, exc):
            note(exc, quietly(django_route)(getattr(self, "request", None)))
            return handle(self, exc)

        cls.handle_exception = handle_with_issue_note

    # --- Breadcrumbs: the hosts this request called, and what they answered.

    def authority(host, port):
        return host if not port or port in (80, 443) else "%s:%s" % (host, port)

    def patch_http_client(module):
        cls = module.HTTPConnection
        getresponse = cls.getresponse

        @functools.wraps(getresponse)
        def getresponse_with_crumb(self, *args, **kwargs):
            tunnel = getattr(self, "_tunnel_host", None)
            host = tunnel or getattr(self, "host", "")
            port = getattr(self, "_tunnel_port", None) if tunnel else getattr(self, "port", None)
            try:
                response = getresponse(self, *args, **kwargs)
            except Exception:
                crumb(authority(host, port), 0)
                raise
            crumb(authority(host, port), getattr(response, "status", 0))
            return response

        cls.getresponse = getresponse_with_crumb

    def patch_httpx(module):
        sync_send, async_send = module.Client.send, module.AsyncClient.send

        def host(request):
            return authority(request.url.host, request.url.port)

        @functools.wraps(sync_send)
        def send_with_crumb(self, request, **kwargs):
            try:
                response = sync_send(self, request, **kwargs)
            except Exception:
                crumb(quietly(host)(request), 0)
                raise
            crumb(quietly(host)(request), response.status_code)
            return response

        @functools.wraps(async_send)
        async def async_send_with_crumb(self, request, **kwargs):
            try:
                response = await async_send(self, request, **kwargs)
            except Exception:
                crumb(quietly(host)(request), 0)
                raise
            crumb(quietly(host)(request), response.status_code)
            return response

        module.Client.send = send_with_crumb
        module.AsyncClient.send = async_send_with_crumb

    def patch_aiohttp(module):
        cls = module.ClientSession
        request = cls._request

        def host(url):
            from urllib.parse import urlsplit

            parts = urlsplit(str(url))
            return authority(parts.hostname or "", parts.port)

        @functools.wraps(request)
        async def request_with_crumb(self, method, str_or_url, **kwargs):
            try:
                response = await request(self, method, str_or_url, **kwargs)
            except Exception:
                crumb(quietly(host)(str_or_url), 0)
                raise
            crumb(quietly(host)(response.url), response.status)
            return response

        cls._request = request_with_crumb

    # --- Patch each module right after it is imported, never import one.

    patches = {
        "threading": patch_threading,
        "starlette._exception_handler": patch_starlette_handler,
        "starlette.middleware.exceptions": patch_starlette_middleware,
        "starlette.applications": patch_starlette_app,
        "flask.app": patch_flask,
        "django.core.handlers.exception": patch_django_errors,
        "django.core.handlers.base": patch_django_handler,
        "rest_framework.views": patch_rest_framework,
        "http.client": patch_http_client,
        "httpx._client": patch_httpx,
        "aiohttp.client": patch_aiohttp,
    }
    for name, patch in patches.items():
        if name in sys.modules:
            quietly(patch)(sys.modules[name])
    looking = set()

    class Finder:
        # A finder only sees names it was asked for, so the lookup for every
        # other import is one dictionary miss.
        @staticmethod
        def find_spec(fullname, path=None, target=None):
            if fullname not in patches or fullname in looking:
                return None
            import importlib.util

            looking.add(fullname)  # so this asks the other finders
            try:
                spec = importlib.util.find_spec(fullname)
            finally:
                looking.discard(fullname)
            patch = patches[fullname]
            loader = getattr(spec, "loader", None)
            execute = getattr(loader, "exec_module", None)
            if execute is None:
                return spec

            def exec_and_patch(module):
                execute(module)
                quietly(patch)(module)

            try:
                loader.exec_module = exec_and_patch
            except AttributeError:
                pass  # a loader that cannot be extended: import it unpatched
            return spec

    sys.meta_path.insert(0, Finder)


try:
    _gregale_issue_capture()
except Exception:  # noqa: BLE001 - the preload must never stop the app starting
    pass
_chain_customer_sitecustomize()
