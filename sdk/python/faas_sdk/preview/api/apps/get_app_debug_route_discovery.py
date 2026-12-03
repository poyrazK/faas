import datetime
from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.debug_route_discovery import DebugRouteDiscovery
from ...models.debug_route_startup_group import (
    DebugRouteStartupGroup,
)
from ...models.get_app_debug_route_discovery_method import (
    GetAppDebugRouteDiscoveryMethod,
)
from ...models.get_app_debug_route_discovery_signal import (
    GetAppDebugRouteDiscoverySignal,
)
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    until: datetime.datetime,
    environment: str | Unset = UNSET,
    signal: GetAppDebugRouteDiscoverySignal | Unset = "errors",
    startup_group: DebugRouteStartupGroup | Unset = UNSET,
    method: GetAppDebugRouteDiscoveryMethod | Unset = UNSET,
    path: str | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_until = until.isoformat()
    params["until"] = json_until

    params["environment"] = environment

    json_signal: str | Unset = UNSET
    if not isinstance(signal, Unset):
        json_signal = signal

    params["signal"] = json_signal

    json_startup_group: str | Unset = UNSET
    if not isinstance(startup_group, Unset):
        json_startup_group = startup_group

    params["startup_group"] = json_startup_group

    json_method: str | Unset = UNSET
    if not isinstance(method, Unset):
        json_method = method

    params["method"] = json_method

    params["path"] = path

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/debug/requests/route-discovery".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> DebugRouteDiscovery | Problem | None:
    if response.status_code == 200:
        response_200 = DebugRouteDiscovery.from_dict(response.json())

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

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[DebugRouteDiscovery | Problem]:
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
    until: datetime.datetime,
    environment: str | Unset = UNSET,
    signal: GetAppDebugRouteDiscoverySignal | Unset = "errors",
    startup_group: DebugRouteStartupGroup | Unset = UNSET,
    method: GetAppDebugRouteDiscoveryMethod | Unset = UNSET,
    path: str | Unset = UNSET,
) -> Response[DebugRouteDiscovery | Problem]:
    """Find serving routes with recurring 5xx or a latency regression.

     Reads one closed five-minute window for the selected app, environment
    and currently serving deployments. Counts use retained request weights
    and exclude platform refusals and deployment-pinned traffic. Up to ten
    findings are returned with confirmed failures first, ordered by 5xx
    count. Sparse or unattributed traffic can make a finding inconclusive.
    With signal=latency, returns the largest verified count-weighted p95
    increase across comparable windows and a retained slow request when available.
    A faster sample, when available, is an individual 2xx below the current
    p95 with the same route, release, window, and cold-start status.
    The matched windows include request counts and p95 by cold-start status
    when enough requests were observed in a group.
    A cold-start sample can identify one individual request with a recorded
    wake from the same route, release, and current window.
    Supply method and path with signal=latency to compare one route across
    those windows, including when its p95 stayed within the baseline range.
    Supply startup_group with signal=latency to select a slow sample at or
    above the group's current p95 and a faster 2xx below it. With method
    and path, the group applies to that route. Without them, routes rank by
    the largest p95 increase in the group, with at least 100 group requests
    in each window. Both overall and startup-group measurements are returned.
    A verified startup-group regression can also include a retained
    baseline request closest to that group's baseline p95.

    Args:
        slug (str):
        until (datetime.datetime):
        environment (str | Unset):
        signal (GetAppDebugRouteDiscoverySignal | Unset):  Default: 'errors'.
        startup_group (DebugRouteStartupGroup | Unset): Startup group selected for latency samples
            and route ranking.
        method (GetAppDebugRouteDiscoveryMethod | Unset):
        path (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DebugRouteDiscovery | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        until=until,
        environment=environment,
        signal=signal,
        startup_group=startup_group,
        method=method,
        path=path,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    until: datetime.datetime,
    environment: str | Unset = UNSET,
    signal: GetAppDebugRouteDiscoverySignal | Unset = "errors",
    startup_group: DebugRouteStartupGroup | Unset = UNSET,
    method: GetAppDebugRouteDiscoveryMethod | Unset = UNSET,
    path: str | Unset = UNSET,
) -> DebugRouteDiscovery | Problem | None:
    """Find serving routes with recurring 5xx or a latency regression.

     Reads one closed five-minute window for the selected app, environment
    and currently serving deployments. Counts use retained request weights
    and exclude platform refusals and deployment-pinned traffic. Up to ten
    findings are returned with confirmed failures first, ordered by 5xx
    count. Sparse or unattributed traffic can make a finding inconclusive.
    With signal=latency, returns the largest verified count-weighted p95
    increase across comparable windows and a retained slow request when available.
    A faster sample, when available, is an individual 2xx below the current
    p95 with the same route, release, window, and cold-start status.
    The matched windows include request counts and p95 by cold-start status
    when enough requests were observed in a group.
    A cold-start sample can identify one individual request with a recorded
    wake from the same route, release, and current window.
    Supply method and path with signal=latency to compare one route across
    those windows, including when its p95 stayed within the baseline range.
    Supply startup_group with signal=latency to select a slow sample at or
    above the group's current p95 and a faster 2xx below it. With method
    and path, the group applies to that route. Without them, routes rank by
    the largest p95 increase in the group, with at least 100 group requests
    in each window. Both overall and startup-group measurements are returned.
    A verified startup-group regression can also include a retained
    baseline request closest to that group's baseline p95.

    Args:
        slug (str):
        until (datetime.datetime):
        environment (str | Unset):
        signal (GetAppDebugRouteDiscoverySignal | Unset):  Default: 'errors'.
        startup_group (DebugRouteStartupGroup | Unset): Startup group selected for latency samples
            and route ranking.
        method (GetAppDebugRouteDiscoveryMethod | Unset):
        path (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DebugRouteDiscovery | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        until=until,
        environment=environment,
        signal=signal,
        startup_group=startup_group,
        method=method,
        path=path,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    until: datetime.datetime,
    environment: str | Unset = UNSET,
    signal: GetAppDebugRouteDiscoverySignal | Unset = "errors",
    startup_group: DebugRouteStartupGroup | Unset = UNSET,
    method: GetAppDebugRouteDiscoveryMethod | Unset = UNSET,
    path: str | Unset = UNSET,
) -> Response[DebugRouteDiscovery | Problem]:
    """Find serving routes with recurring 5xx or a latency regression.

     Reads one closed five-minute window for the selected app, environment
    and currently serving deployments. Counts use retained request weights
    and exclude platform refusals and deployment-pinned traffic. Up to ten
    findings are returned with confirmed failures first, ordered by 5xx
    count. Sparse or unattributed traffic can make a finding inconclusive.
    With signal=latency, returns the largest verified count-weighted p95
    increase across comparable windows and a retained slow request when available.
    A faster sample, when available, is an individual 2xx below the current
    p95 with the same route, release, window, and cold-start status.
    The matched windows include request counts and p95 by cold-start status
    when enough requests were observed in a group.
    A cold-start sample can identify one individual request with a recorded
    wake from the same route, release, and current window.
    Supply method and path with signal=latency to compare one route across
    those windows, including when its p95 stayed within the baseline range.
    Supply startup_group with signal=latency to select a slow sample at or
    above the group's current p95 and a faster 2xx below it. With method
    and path, the group applies to that route. Without them, routes rank by
    the largest p95 increase in the group, with at least 100 group requests
    in each window. Both overall and startup-group measurements are returned.
    A verified startup-group regression can also include a retained
    baseline request closest to that group's baseline p95.

    Args:
        slug (str):
        until (datetime.datetime):
        environment (str | Unset):
        signal (GetAppDebugRouteDiscoverySignal | Unset):  Default: 'errors'.
        startup_group (DebugRouteStartupGroup | Unset): Startup group selected for latency samples
            and route ranking.
        method (GetAppDebugRouteDiscoveryMethod | Unset):
        path (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DebugRouteDiscovery | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        until=until,
        environment=environment,
        signal=signal,
        startup_group=startup_group,
        method=method,
        path=path,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    until: datetime.datetime,
    environment: str | Unset = UNSET,
    signal: GetAppDebugRouteDiscoverySignal | Unset = "errors",
    startup_group: DebugRouteStartupGroup | Unset = UNSET,
    method: GetAppDebugRouteDiscoveryMethod | Unset = UNSET,
    path: str | Unset = UNSET,
) -> DebugRouteDiscovery | Problem | None:
    """Find serving routes with recurring 5xx or a latency regression.

     Reads one closed five-minute window for the selected app, environment
    and currently serving deployments. Counts use retained request weights
    and exclude platform refusals and deployment-pinned traffic. Up to ten
    findings are returned with confirmed failures first, ordered by 5xx
    count. Sparse or unattributed traffic can make a finding inconclusive.
    With signal=latency, returns the largest verified count-weighted p95
    increase across comparable windows and a retained slow request when available.
    A faster sample, when available, is an individual 2xx below the current
    p95 with the same route, release, window, and cold-start status.
    The matched windows include request counts and p95 by cold-start status
    when enough requests were observed in a group.
    A cold-start sample can identify one individual request with a recorded
    wake from the same route, release, and current window.
    Supply method and path with signal=latency to compare one route across
    those windows, including when its p95 stayed within the baseline range.
    Supply startup_group with signal=latency to select a slow sample at or
    above the group's current p95 and a faster 2xx below it. With method
    and path, the group applies to that route. Without them, routes rank by
    the largest p95 increase in the group, with at least 100 group requests
    in each window. Both overall and startup-group measurements are returned.
    A verified startup-group regression can also include a retained
    baseline request closest to that group's baseline p95.

    Args:
        slug (str):
        until (datetime.datetime):
        environment (str | Unset):
        signal (GetAppDebugRouteDiscoverySignal | Unset):  Default: 'errors'.
        startup_group (DebugRouteStartupGroup | Unset): Startup group selected for latency samples
            and route ranking.
        method (GetAppDebugRouteDiscoveryMethod | Unset):
        path (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DebugRouteDiscovery | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            until=until,
            environment=environment,
            signal=signal,
            startup_group=startup_group,
            method=method,
            path=path,
        )
    ).parsed
