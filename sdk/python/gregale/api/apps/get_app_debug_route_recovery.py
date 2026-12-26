import datetime
from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.debug_route_recovery_evidence import DebugRouteRecoveryEvidence
from ...models.debug_route_startup_group import DebugRouteStartupGroup
from ...models.get_app_debug_route_recovery_method import (
    GetAppDebugRouteRecoveryMethod,
)
from ...models.get_app_debug_route_recovery_signal import (
    GetAppDebugRouteRecoverySignal,
)
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    method: GetAppDebugRouteRecoveryMethod,
    path: str,
    until: datetime.datetime,
    window_minutes: int | Unset = UNSET,
    compare_rollout: bool | Unset = False,
    include_runtime: bool | Unset = False,
    compare_success: bool | Unset = False,
    signal: GetAppDebugRouteRecoverySignal | Unset = "errors",
    startup_group: DebugRouteStartupGroup | Unset = UNSET,
    environment: str | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_method: str = method
    params["method"] = json_method

    params["path"] = path

    json_until = until.isoformat()
    params["until"] = json_until

    params["window_minutes"] = window_minutes

    params["compare_rollout"] = compare_rollout

    params["include_runtime"] = include_runtime

    params["compare_success"] = compare_success

    json_signal: str | Unset = UNSET
    if not isinstance(signal, Unset):
        json_signal = signal

    params["signal"] = json_signal

    json_startup_group: str | Unset = UNSET
    if not isinstance(startup_group, Unset):
        json_startup_group = startup_group

    params["startup_group"] = json_startup_group

    params["environment"] = environment

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/debug/requests/route-recovery".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> DebugRouteRecoveryEvidence | Problem | None:
    if response.status_code == 200:
        response_200 = DebugRouteRecoveryEvidence.from_dict(response.json())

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
) -> Response[DebugRouteRecoveryEvidence | Problem]:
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
    method: GetAppDebugRouteRecoveryMethod,
    path: str,
    until: datetime.datetime,
    window_minutes: int | Unset = UNSET,
    compare_rollout: bool | Unset = False,
    include_runtime: bool | Unset = False,
    compare_success: bool | Unset = False,
    signal: GetAppDebugRouteRecoverySignal | Unset = "errors",
    startup_group: DebugRouteStartupGroup | Unset = UNSET,
    environment: str | Unset = UNSET,
) -> Response[DebugRouteRecoveryEvidence | Problem]:
    """Read observed request counts for an exact route.

     By default, reads a five-minute window of passive request telemetry for
    the selected app, environment, and currently serving deployments.
    Extended windows require complete coverage and one release serving
    at full traffic throughout the interval. Counts include the request
    weight of retained rows and exclude platform refusals and
    deployment-pinned traffic. Coverage reports whether the window can be
    used. The optional example points to a retained 5xx. Failure samples
    include up to five of the latest retained 5xx rows with weight one.
    An optional comparison reads the full route windows before and after
    the current release's recorded rollout within the past hour.
    The latency signal can include an individual request at or above p95
    from the same window, preferring HTTP 2xx.
    It includes warm and cold-start request counts and the weighted p95
    of each group when at least 100 requests were observed in that group.
    With startup_group, it can also include an individual request closest
    to that group's p95, regardless of the group's recovery verdict.

    Args:
        slug (str):
        method (GetAppDebugRouteRecoveryMethod):
        path (str):
        until (datetime.datetime):
        window_minutes (int | Unset):
        compare_rollout (bool | Unset):  Default: False.
        include_runtime (bool | Unset):  Default: False.
        compare_success (bool | Unset):  Default: False.
        signal (GetAppDebugRouteRecoverySignal | Unset):  Default: 'errors'.
        startup_group (DebugRouteStartupGroup | Unset): Startup group selected for latency samples
            and route ranking.
        environment (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DebugRouteRecoveryEvidence | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        method=method,
        path=path,
        until=until,
        window_minutes=window_minutes,
        compare_rollout=compare_rollout,
        include_runtime=include_runtime,
        compare_success=compare_success,
        signal=signal,
        startup_group=startup_group,
        environment=environment,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    method: GetAppDebugRouteRecoveryMethod,
    path: str,
    until: datetime.datetime,
    window_minutes: int | Unset = UNSET,
    compare_rollout: bool | Unset = False,
    include_runtime: bool | Unset = False,
    compare_success: bool | Unset = False,
    signal: GetAppDebugRouteRecoverySignal | Unset = "errors",
    startup_group: DebugRouteStartupGroup | Unset = UNSET,
    environment: str | Unset = UNSET,
) -> DebugRouteRecoveryEvidence | Problem | None:
    """Read observed request counts for an exact route.

     By default, reads a five-minute window of passive request telemetry for
    the selected app, environment, and currently serving deployments.
    Extended windows require complete coverage and one release serving
    at full traffic throughout the interval. Counts include the request
    weight of retained rows and exclude platform refusals and
    deployment-pinned traffic. Coverage reports whether the window can be
    used. The optional example points to a retained 5xx. Failure samples
    include up to five of the latest retained 5xx rows with weight one.
    An optional comparison reads the full route windows before and after
    the current release's recorded rollout within the past hour.
    The latency signal can include an individual request at or above p95
    from the same window, preferring HTTP 2xx.
    It includes warm and cold-start request counts and the weighted p95
    of each group when at least 100 requests were observed in that group.
    With startup_group, it can also include an individual request closest
    to that group's p95, regardless of the group's recovery verdict.

    Args:
        slug (str):
        method (GetAppDebugRouteRecoveryMethod):
        path (str):
        until (datetime.datetime):
        window_minutes (int | Unset):
        compare_rollout (bool | Unset):  Default: False.
        include_runtime (bool | Unset):  Default: False.
        compare_success (bool | Unset):  Default: False.
        signal (GetAppDebugRouteRecoverySignal | Unset):  Default: 'errors'.
        startup_group (DebugRouteStartupGroup | Unset): Startup group selected for latency samples
            and route ranking.
        environment (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DebugRouteRecoveryEvidence | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        method=method,
        path=path,
        until=until,
        window_minutes=window_minutes,
        compare_rollout=compare_rollout,
        include_runtime=include_runtime,
        compare_success=compare_success,
        signal=signal,
        startup_group=startup_group,
        environment=environment,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    method: GetAppDebugRouteRecoveryMethod,
    path: str,
    until: datetime.datetime,
    window_minutes: int | Unset = UNSET,
    compare_rollout: bool | Unset = False,
    include_runtime: bool | Unset = False,
    compare_success: bool | Unset = False,
    signal: GetAppDebugRouteRecoverySignal | Unset = "errors",
    startup_group: DebugRouteStartupGroup | Unset = UNSET,
    environment: str | Unset = UNSET,
) -> Response[DebugRouteRecoveryEvidence | Problem]:
    """Read observed request counts for an exact route.

     By default, reads a five-minute window of passive request telemetry for
    the selected app, environment, and currently serving deployments.
    Extended windows require complete coverage and one release serving
    at full traffic throughout the interval. Counts include the request
    weight of retained rows and exclude platform refusals and
    deployment-pinned traffic. Coverage reports whether the window can be
    used. The optional example points to a retained 5xx. Failure samples
    include up to five of the latest retained 5xx rows with weight one.
    An optional comparison reads the full route windows before and after
    the current release's recorded rollout within the past hour.
    The latency signal can include an individual request at or above p95
    from the same window, preferring HTTP 2xx.
    It includes warm and cold-start request counts and the weighted p95
    of each group when at least 100 requests were observed in that group.
    With startup_group, it can also include an individual request closest
    to that group's p95, regardless of the group's recovery verdict.

    Args:
        slug (str):
        method (GetAppDebugRouteRecoveryMethod):
        path (str):
        until (datetime.datetime):
        window_minutes (int | Unset):
        compare_rollout (bool | Unset):  Default: False.
        include_runtime (bool | Unset):  Default: False.
        compare_success (bool | Unset):  Default: False.
        signal (GetAppDebugRouteRecoverySignal | Unset):  Default: 'errors'.
        startup_group (DebugRouteStartupGroup | Unset): Startup group selected for latency samples
            and route ranking.
        environment (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DebugRouteRecoveryEvidence | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        method=method,
        path=path,
        until=until,
        window_minutes=window_minutes,
        compare_rollout=compare_rollout,
        include_runtime=include_runtime,
        compare_success=compare_success,
        signal=signal,
        startup_group=startup_group,
        environment=environment,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    method: GetAppDebugRouteRecoveryMethod,
    path: str,
    until: datetime.datetime,
    window_minutes: int | Unset = UNSET,
    compare_rollout: bool | Unset = False,
    include_runtime: bool | Unset = False,
    compare_success: bool | Unset = False,
    signal: GetAppDebugRouteRecoverySignal | Unset = "errors",
    startup_group: DebugRouteStartupGroup | Unset = UNSET,
    environment: str | Unset = UNSET,
) -> DebugRouteRecoveryEvidence | Problem | None:
    """Read observed request counts for an exact route.

     By default, reads a five-minute window of passive request telemetry for
    the selected app, environment, and currently serving deployments.
    Extended windows require complete coverage and one release serving
    at full traffic throughout the interval. Counts include the request
    weight of retained rows and exclude platform refusals and
    deployment-pinned traffic. Coverage reports whether the window can be
    used. The optional example points to a retained 5xx. Failure samples
    include up to five of the latest retained 5xx rows with weight one.
    An optional comparison reads the full route windows before and after
    the current release's recorded rollout within the past hour.
    The latency signal can include an individual request at or above p95
    from the same window, preferring HTTP 2xx.
    It includes warm and cold-start request counts and the weighted p95
    of each group when at least 100 requests were observed in that group.
    With startup_group, it can also include an individual request closest
    to that group's p95, regardless of the group's recovery verdict.

    Args:
        slug (str):
        method (GetAppDebugRouteRecoveryMethod):
        path (str):
        until (datetime.datetime):
        window_minutes (int | Unset):
        compare_rollout (bool | Unset):  Default: False.
        include_runtime (bool | Unset):  Default: False.
        compare_success (bool | Unset):  Default: False.
        signal (GetAppDebugRouteRecoverySignal | Unset):  Default: 'errors'.
        startup_group (DebugRouteStartupGroup | Unset): Startup group selected for latency samples
            and route ranking.
        environment (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DebugRouteRecoveryEvidence | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            method=method,
            path=path,
            until=until,
            window_minutes=window_minutes,
            compare_rollout=compare_rollout,
            include_runtime=include_runtime,
            compare_success=compare_success,
            signal=signal,
            startup_group=startup_group,
            environment=environment,
        )
    ).parsed
