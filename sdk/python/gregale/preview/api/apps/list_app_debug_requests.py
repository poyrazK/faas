import datetime
from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.debug_telemetry_list_response import DebugTelemetryListResponse
from ...models.list_app_debug_requests_method import ListAppDebugRequestsMethod
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    from_: datetime.datetime | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    method: ListAppDebugRequestsMethod | Unset = UNSET,
    min_status: int | Unset = UNSET,
    since: None | str | Unset = UNSET,
    limit: int | None | Unset = 20,
    exact_route: bool | Unset = False,
    warm_only: bool | Unset = False,
    route: None | str | Unset = UNSET,
    deployment_id: None | Unset | UUID = UNSET,
    status: int | None | Unset = UNSET,
    cold_boot: bool | None | Unset = UNSET,
    consumer_id: None | str | Unset = UNSET,
    min_latency_ms: int | None | Unset = UNSET,
    cursor: None | str | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_from_: str | Unset = UNSET
    if not isinstance(from_, Unset):
        json_from_ = from_.isoformat()
    params["from"] = json_from_

    json_until: str | Unset = UNSET
    if not isinstance(until, Unset):
        json_until = until.isoformat()
    params["until"] = json_until

    json_method: str | Unset = UNSET
    if not isinstance(method, Unset):
        json_method = method

    params["method"] = json_method

    params["min_status"] = min_status

    json_since: None | str | Unset
    if isinstance(since, Unset):
        json_since = UNSET
    else:
        json_since = since
    params["since"] = json_since

    json_limit: int | None | Unset
    if isinstance(limit, Unset):
        json_limit = UNSET
    else:
        json_limit = limit
    params["limit"] = json_limit

    params["exact_route"] = exact_route

    params["warm_only"] = warm_only

    json_route: None | str | Unset
    if isinstance(route, Unset):
        json_route = UNSET
    else:
        json_route = route
    params["route"] = json_route

    json_deployment_id: None | str | Unset
    if isinstance(deployment_id, Unset):
        json_deployment_id = UNSET
    elif isinstance(deployment_id, UUID):
        json_deployment_id = str(deployment_id)
    else:
        json_deployment_id = deployment_id
    params["deployment_id"] = json_deployment_id

    json_status: int | None | Unset
    if isinstance(status, Unset):
        json_status = UNSET
    else:
        json_status = status
    params["status"] = json_status

    json_cold_boot: bool | None | Unset
    if isinstance(cold_boot, Unset):
        json_cold_boot = UNSET
    else:
        json_cold_boot = cold_boot
    params["cold_boot"] = json_cold_boot

    json_consumer_id: None | str | Unset
    if isinstance(consumer_id, Unset):
        json_consumer_id = UNSET
    else:
        json_consumer_id = consumer_id
    params["consumer_id"] = json_consumer_id

    json_min_latency_ms: int | None | Unset
    if isinstance(min_latency_ms, Unset):
        json_min_latency_ms = UNSET
    else:
        json_min_latency_ms = min_latency_ms
    params["min_latency_ms"] = json_min_latency_ms

    json_cursor: None | str | Unset
    if isinstance(cursor, Unset):
        json_cursor = UNSET
    else:
        json_cursor = cursor
    params["cursor"] = json_cursor

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/debug/requests".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> DebugTelemetryListResponse | Problem | None:
    if response.status_code == 200:
        response_200 = DebugTelemetryListResponse.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 402:
        response_402 = Problem.from_dict(response.json())

        return response_402

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[DebugTelemetryListResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    from_: datetime.datetime | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    method: ListAppDebugRequestsMethod | Unset = UNSET,
    min_status: int | Unset = UNSET,
    since: None | str | Unset = UNSET,
    limit: int | None | Unset = 20,
    exact_route: bool | Unset = False,
    warm_only: bool | Unset = False,
    route: None | str | Unset = UNSET,
    deployment_id: None | Unset | UUID = UNSET,
    status: int | None | Unset = UNSET,
    cold_boot: bool | None | Unset = UNSET,
    consumer_id: None | str | Unset = UNSET,
    min_latency_ms: int | None | Unset = UNSET,
    cursor: None | str | Unset = UNSET,
) -> Response[DebugTelemetryListResponse | Problem]:
    r"""Per-app request telemetry.

     Recent request telemetry rows for an app — status, latency_ms, route,
    method, deployment_id, cold_boot, trace_id, received_at, and the
    number of original requests represented by each collapsed row. Rows
    are split by bounded latency bucket so aggregate percentiles retain
    distribution signal; `latency_ms` is that bucket's inclusive upper
    bound (and can therefore be slightly conservative).
    The endpoint is plan-gated by
    `DebugTelemetryEnabled` (Free off; Hobby/Pro/Scale on).
    The window is clamped to `DebugTelemetryRetentionDays`
    (Hobby 3d, Pro 7d, Scale 14d). When the clamp fires, the
    effective `since` is returned in the response so the
    dashboard can render a \"you widened past the cap\" tile. Results are
    cursor-paginated in `(received_at DESC, id DESC)` order. The opaque
    cursor pins the effective window, route, and every supplied filter, so callers can safely
    walk pages while new telemetry arrives. `complete` is true only when
    every retained row in that bounded window is present in the page.
    Filters are applied before pagination and echoed in `filters` so an
    incident link can be reproduced exactly.
    Returns 200 with `requests: []` when no rows exist in the
    window — never 404. Cross-account slug is 404 (IDOR-safe;
    byte-identical to \"no such app\").

    Args:
        slug (str):
        from_ (datetime.datetime | Unset):
        until (datetime.datetime | Unset):
        method (ListAppDebugRequestsMethod | Unset):
        min_status (int | Unset):
        since (None | str | Unset):
        limit (int | None | Unset):  Default: 20.
        exact_route (bool | Unset):  Default: False.
        warm_only (bool | Unset):  Default: False.
        route (None | str | Unset):
        deployment_id (None | Unset | UUID):
        status (int | None | Unset):
        cold_boot (bool | None | Unset):
        consumer_id (None | str | Unset):
        min_latency_ms (int | None | Unset):
        cursor (None | str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DebugTelemetryListResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        from_=from_,
        until=until,
        method=method,
        min_status=min_status,
        since=since,
        limit=limit,
        exact_route=exact_route,
        warm_only=warm_only,
        route=route,
        deployment_id=deployment_id,
        status=status,
        cold_boot=cold_boot,
        consumer_id=consumer_id,
        min_latency_ms=min_latency_ms,
        cursor=cursor,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    from_: datetime.datetime | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    method: ListAppDebugRequestsMethod | Unset = UNSET,
    min_status: int | Unset = UNSET,
    since: None | str | Unset = UNSET,
    limit: int | None | Unset = 20,
    exact_route: bool | Unset = False,
    warm_only: bool | Unset = False,
    route: None | str | Unset = UNSET,
    deployment_id: None | Unset | UUID = UNSET,
    status: int | None | Unset = UNSET,
    cold_boot: bool | None | Unset = UNSET,
    consumer_id: None | str | Unset = UNSET,
    min_latency_ms: int | None | Unset = UNSET,
    cursor: None | str | Unset = UNSET,
) -> DebugTelemetryListResponse | Problem | None:
    r"""Per-app request telemetry.

     Recent request telemetry rows for an app — status, latency_ms, route,
    method, deployment_id, cold_boot, trace_id, received_at, and the
    number of original requests represented by each collapsed row. Rows
    are split by bounded latency bucket so aggregate percentiles retain
    distribution signal; `latency_ms` is that bucket's inclusive upper
    bound (and can therefore be slightly conservative).
    The endpoint is plan-gated by
    `DebugTelemetryEnabled` (Free off; Hobby/Pro/Scale on).
    The window is clamped to `DebugTelemetryRetentionDays`
    (Hobby 3d, Pro 7d, Scale 14d). When the clamp fires, the
    effective `since` is returned in the response so the
    dashboard can render a \"you widened past the cap\" tile. Results are
    cursor-paginated in `(received_at DESC, id DESC)` order. The opaque
    cursor pins the effective window, route, and every supplied filter, so callers can safely
    walk pages while new telemetry arrives. `complete` is true only when
    every retained row in that bounded window is present in the page.
    Filters are applied before pagination and echoed in `filters` so an
    incident link can be reproduced exactly.
    Returns 200 with `requests: []` when no rows exist in the
    window — never 404. Cross-account slug is 404 (IDOR-safe;
    byte-identical to \"no such app\").

    Args:
        slug (str):
        from_ (datetime.datetime | Unset):
        until (datetime.datetime | Unset):
        method (ListAppDebugRequestsMethod | Unset):
        min_status (int | Unset):
        since (None | str | Unset):
        limit (int | None | Unset):  Default: 20.
        exact_route (bool | Unset):  Default: False.
        warm_only (bool | Unset):  Default: False.
        route (None | str | Unset):
        deployment_id (None | Unset | UUID):
        status (int | None | Unset):
        cold_boot (bool | None | Unset):
        consumer_id (None | str | Unset):
        min_latency_ms (int | None | Unset):
        cursor (None | str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DebugTelemetryListResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        from_=from_,
        until=until,
        method=method,
        min_status=min_status,
        since=since,
        limit=limit,
        exact_route=exact_route,
        warm_only=warm_only,
        route=route,
        deployment_id=deployment_id,
        status=status,
        cold_boot=cold_boot,
        consumer_id=consumer_id,
        min_latency_ms=min_latency_ms,
        cursor=cursor,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    from_: datetime.datetime | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    method: ListAppDebugRequestsMethod | Unset = UNSET,
    min_status: int | Unset = UNSET,
    since: None | str | Unset = UNSET,
    limit: int | None | Unset = 20,
    exact_route: bool | Unset = False,
    warm_only: bool | Unset = False,
    route: None | str | Unset = UNSET,
    deployment_id: None | Unset | UUID = UNSET,
    status: int | None | Unset = UNSET,
    cold_boot: bool | None | Unset = UNSET,
    consumer_id: None | str | Unset = UNSET,
    min_latency_ms: int | None | Unset = UNSET,
    cursor: None | str | Unset = UNSET,
) -> Response[DebugTelemetryListResponse | Problem]:
    r"""Per-app request telemetry.

     Recent request telemetry rows for an app — status, latency_ms, route,
    method, deployment_id, cold_boot, trace_id, received_at, and the
    number of original requests represented by each collapsed row. Rows
    are split by bounded latency bucket so aggregate percentiles retain
    distribution signal; `latency_ms` is that bucket's inclusive upper
    bound (and can therefore be slightly conservative).
    The endpoint is plan-gated by
    `DebugTelemetryEnabled` (Free off; Hobby/Pro/Scale on).
    The window is clamped to `DebugTelemetryRetentionDays`
    (Hobby 3d, Pro 7d, Scale 14d). When the clamp fires, the
    effective `since` is returned in the response so the
    dashboard can render a \"you widened past the cap\" tile. Results are
    cursor-paginated in `(received_at DESC, id DESC)` order. The opaque
    cursor pins the effective window, route, and every supplied filter, so callers can safely
    walk pages while new telemetry arrives. `complete` is true only when
    every retained row in that bounded window is present in the page.
    Filters are applied before pagination and echoed in `filters` so an
    incident link can be reproduced exactly.
    Returns 200 with `requests: []` when no rows exist in the
    window — never 404. Cross-account slug is 404 (IDOR-safe;
    byte-identical to \"no such app\").

    Args:
        slug (str):
        from_ (datetime.datetime | Unset):
        until (datetime.datetime | Unset):
        method (ListAppDebugRequestsMethod | Unset):
        min_status (int | Unset):
        since (None | str | Unset):
        limit (int | None | Unset):  Default: 20.
        exact_route (bool | Unset):  Default: False.
        warm_only (bool | Unset):  Default: False.
        route (None | str | Unset):
        deployment_id (None | Unset | UUID):
        status (int | None | Unset):
        cold_boot (bool | None | Unset):
        consumer_id (None | str | Unset):
        min_latency_ms (int | None | Unset):
        cursor (None | str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DebugTelemetryListResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        from_=from_,
        until=until,
        method=method,
        min_status=min_status,
        since=since,
        limit=limit,
        exact_route=exact_route,
        warm_only=warm_only,
        route=route,
        deployment_id=deployment_id,
        status=status,
        cold_boot=cold_boot,
        consumer_id=consumer_id,
        min_latency_ms=min_latency_ms,
        cursor=cursor,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    from_: datetime.datetime | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    method: ListAppDebugRequestsMethod | Unset = UNSET,
    min_status: int | Unset = UNSET,
    since: None | str | Unset = UNSET,
    limit: int | None | Unset = 20,
    exact_route: bool | Unset = False,
    warm_only: bool | Unset = False,
    route: None | str | Unset = UNSET,
    deployment_id: None | Unset | UUID = UNSET,
    status: int | None | Unset = UNSET,
    cold_boot: bool | None | Unset = UNSET,
    consumer_id: None | str | Unset = UNSET,
    min_latency_ms: int | None | Unset = UNSET,
    cursor: None | str | Unset = UNSET,
) -> DebugTelemetryListResponse | Problem | None:
    r"""Per-app request telemetry.

     Recent request telemetry rows for an app — status, latency_ms, route,
    method, deployment_id, cold_boot, trace_id, received_at, and the
    number of original requests represented by each collapsed row. Rows
    are split by bounded latency bucket so aggregate percentiles retain
    distribution signal; `latency_ms` is that bucket's inclusive upper
    bound (and can therefore be slightly conservative).
    The endpoint is plan-gated by
    `DebugTelemetryEnabled` (Free off; Hobby/Pro/Scale on).
    The window is clamped to `DebugTelemetryRetentionDays`
    (Hobby 3d, Pro 7d, Scale 14d). When the clamp fires, the
    effective `since` is returned in the response so the
    dashboard can render a \"you widened past the cap\" tile. Results are
    cursor-paginated in `(received_at DESC, id DESC)` order. The opaque
    cursor pins the effective window, route, and every supplied filter, so callers can safely
    walk pages while new telemetry arrives. `complete` is true only when
    every retained row in that bounded window is present in the page.
    Filters are applied before pagination and echoed in `filters` so an
    incident link can be reproduced exactly.
    Returns 200 with `requests: []` when no rows exist in the
    window — never 404. Cross-account slug is 404 (IDOR-safe;
    byte-identical to \"no such app\").

    Args:
        slug (str):
        from_ (datetime.datetime | Unset):
        until (datetime.datetime | Unset):
        method (ListAppDebugRequestsMethod | Unset):
        min_status (int | Unset):
        since (None | str | Unset):
        limit (int | None | Unset):  Default: 20.
        exact_route (bool | Unset):  Default: False.
        warm_only (bool | Unset):  Default: False.
        route (None | str | Unset):
        deployment_id (None | Unset | UUID):
        status (int | None | Unset):
        cold_boot (bool | None | Unset):
        consumer_id (None | str | Unset):
        min_latency_ms (int | None | Unset):
        cursor (None | str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DebugTelemetryListResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            from_=from_,
            until=until,
            method=method,
            min_status=min_status,
            since=since,
            limit=limit,
            exact_route=exact_route,
            warm_only=warm_only,
            route=route,
            deployment_id=deployment_id,
            status=status,
            cold_boot=cold_boot,
            consumer_id=consumer_id,
            min_latency_ms=min_latency_ms,
            cursor=cursor,
        )
    ).parsed
