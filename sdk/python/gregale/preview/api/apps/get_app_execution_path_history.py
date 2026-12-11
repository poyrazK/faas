import datetime
from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.execution_path_history_response import ExecutionPathHistoryResponse
from ...models.get_app_execution_path_history_method import (
    GetAppExecutionPathHistoryMethod,
)
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    route: str,
    method: GetAppExecutionPathHistoryMethod,
    until: datetime.datetime | Unset = UNSET,
    budget_ms: int | Unset = 500,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["route"] = route

    json_method: str = method
    params["method"] = json_method

    json_until: str | Unset = UNSET
    if not isinstance(until, Unset):
        json_until = until.isoformat()
    params["until"] = json_until

    params["budget_ms"] = budget_ms

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/analytics/execution-path-history".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ExecutionPathHistoryResponse | Problem | None:
    if response.status_code == 200:
        response_200 = ExecutionPathHistoryResponse.from_dict(response.json())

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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ExecutionPathHistoryResponse | Problem]:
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
    route: str,
    method: GetAppExecutionPathHistoryMethod,
    until: datetime.datetime | Unset = UNSET,
    budget_ms: int | Unset = 500,
) -> Response[ExecutionPathHistoryResponse | Problem]:
    """Hourly latency and traffic by execution path for a route.

     Returns up to seven days of settled UTC hours within plan retention
    and compares the latest 24 hours with the previous 24 hours. Histogram
    percentiles interpolate within buckets. Budget counts are bounded when
    the selected budget falls inside a bucket. Path coverage is reconciled
    with ordinary route rollups, and the 24-hour windows also report
    the platform's telemetry coverage when it can be verified.

    Args:
        slug (str):
        route (str):
        method (GetAppExecutionPathHistoryMethod):
        until (datetime.datetime | Unset):
        budget_ms (int | Unset):  Default: 500.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ExecutionPathHistoryResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        route=route,
        method=method,
        until=until,
        budget_ms=budget_ms,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    route: str,
    method: GetAppExecutionPathHistoryMethod,
    until: datetime.datetime | Unset = UNSET,
    budget_ms: int | Unset = 500,
) -> ExecutionPathHistoryResponse | Problem | None:
    """Hourly latency and traffic by execution path for a route.

     Returns up to seven days of settled UTC hours within plan retention
    and compares the latest 24 hours with the previous 24 hours. Histogram
    percentiles interpolate within buckets. Budget counts are bounded when
    the selected budget falls inside a bucket. Path coverage is reconciled
    with ordinary route rollups, and the 24-hour windows also report
    the platform's telemetry coverage when it can be verified.

    Args:
        slug (str):
        route (str):
        method (GetAppExecutionPathHistoryMethod):
        until (datetime.datetime | Unset):
        budget_ms (int | Unset):  Default: 500.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ExecutionPathHistoryResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        route=route,
        method=method,
        until=until,
        budget_ms=budget_ms,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    route: str,
    method: GetAppExecutionPathHistoryMethod,
    until: datetime.datetime | Unset = UNSET,
    budget_ms: int | Unset = 500,
) -> Response[ExecutionPathHistoryResponse | Problem]:
    """Hourly latency and traffic by execution path for a route.

     Returns up to seven days of settled UTC hours within plan retention
    and compares the latest 24 hours with the previous 24 hours. Histogram
    percentiles interpolate within buckets. Budget counts are bounded when
    the selected budget falls inside a bucket. Path coverage is reconciled
    with ordinary route rollups, and the 24-hour windows also report
    the platform's telemetry coverage when it can be verified.

    Args:
        slug (str):
        route (str):
        method (GetAppExecutionPathHistoryMethod):
        until (datetime.datetime | Unset):
        budget_ms (int | Unset):  Default: 500.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ExecutionPathHistoryResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        route=route,
        method=method,
        until=until,
        budget_ms=budget_ms,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    route: str,
    method: GetAppExecutionPathHistoryMethod,
    until: datetime.datetime | Unset = UNSET,
    budget_ms: int | Unset = 500,
) -> ExecutionPathHistoryResponse | Problem | None:
    """Hourly latency and traffic by execution path for a route.

     Returns up to seven days of settled UTC hours within plan retention
    and compares the latest 24 hours with the previous 24 hours. Histogram
    percentiles interpolate within buckets. Budget counts are bounded when
    the selected budget falls inside a bucket. Path coverage is reconciled
    with ordinary route rollups, and the 24-hour windows also report
    the platform's telemetry coverage when it can be verified.

    Args:
        slug (str):
        route (str):
        method (GetAppExecutionPathHistoryMethod):
        until (datetime.datetime | Unset):
        budget_ms (int | Unset):  Default: 500.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ExecutionPathHistoryResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            route=route,
            method=method,
            until=until,
            budget_ms=budget_ms,
        )
    ).parsed
