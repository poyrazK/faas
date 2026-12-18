from typing import Literal

DebugRouteRuntimeEventKind = Literal["instances.liveness_failed", "instances.workload_oom_failed"]

DEBUG_ROUTE_RUNTIME_EVENT_KIND_VALUES: set[DebugRouteRuntimeEventKind] = {
    "instances.liveness_failed",
    "instances.workload_oom_failed",
}


def check_debug_route_runtime_event_kind(value: str) -> DebugRouteRuntimeEventKind:
    if value in DEBUG_ROUTE_RUNTIME_EVENT_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEBUG_ROUTE_RUNTIME_EVENT_KIND_VALUES!r}")
