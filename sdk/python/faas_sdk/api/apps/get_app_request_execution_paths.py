import datetime
from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.get_app_request_execution_paths_method import (
    GetAppRequestExecutionPathsMethod,
)
from ...models.problem import Problem
from ...models.request_execution_paths_response import RequestExecutionPathsResponse
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    since: str | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    route: str | Unset = UNSET,
    method: GetAppRequestExecutionPathsMethod | Unset = UNSET,
    deployment_id: UUID | Unset = UNSET,
    matched_minute: list[datetime.datetime] | Unset = UNSET,
    budget_ms: int | Unset = 500,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["since"] = since

    json_until: str | Unset = UNSET
    if not isinstance(until, Unset):
        json_until = until.isoformat()
    params["until"] = json_until

    params["route"] = route

    json_method: str | Unset = UNSET
    if not isinstance(method, Unset):
        json_method = method

    params["method"] = json_method

    json_deployment_id: str | Unset = UNSET
    if not isinstance(deployment_id, Unset):
        json_deployment_id = str(deployment_id)
    params["deployment_id"] = json_deployment_id

    json_matched_minute: list[str] | Unset = UNSET
    if not isinstance(matched_minute, Unset):
        json_matched_minute = []
        for matched_minute_item_data in matched_minute:
            matched_minute_item = matched_minute_item_data.isoformat()
            json_matched_minute.append(matched_minute_item)

    params["matched_minute"] = json_matched_minute

    params["budget_ms"] = budget_ms

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/analytics/execution-paths".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | RequestExecutionPathsResponse | None:
    if response.status_code == 200:
        response_200 = RequestExecutionPathsResponse.from_dict(response.json())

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
) -> Response[Problem | RequestExecutionPathsResponse]:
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
    since: str | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    route: str | Unset = UNSET,
    method: GetAppRequestExecutionPathsMethod | Unset = UNSET,
    deployment_id: UUID | Unset = UNSET,
    matched_minute: list[datetime.datetime] | Unset = UNSET,
    budget_ms: int | Unset = 500,
) -> Response[Problem | RequestExecutionPathsResponse]:
    """Latency by request execution path.

     Summarizes retained, ordinary requests over the selected half-open window,
    limited to six hours and the newest 50,000 stored aggregates. Counts and
    percentiles weight each aggregate by its number of requests. Aggregated
    latency values use bucket upper bounds, including for budget comparisons.
    Older requests lacking execution evidence are counted as unknown. Observed
    wakes are distinct wake IDs shared by requests that waited for them.

    Args:
        slug (str):
        since (str | Unset):
        until (datetime.datetime | Unset):
        route (str | Unset):
        method (GetAppRequestExecutionPathsMethod | Unset):
        deployment_id (UUID | Unset):
        matched_minute (list[datetime.datetime] | Unset):
        budget_ms (int | Unset):  Default: 500.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RequestExecutionPathsResponse]
    """

    kwargs = _get_kwargs(
        slug=slug,
        since=since,
        until=until,
        route=route,
        method=method,
        deployment_id=deployment_id,
        matched_minute=matched_minute,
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
    since: str | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    route: str | Unset = UNSET,
    method: GetAppRequestExecutionPathsMethod | Unset = UNSET,
    deployment_id: UUID | Unset = UNSET,
    matched_minute: list[datetime.datetime] | Unset = UNSET,
    budget_ms: int | Unset = 500,
) -> Problem | RequestExecutionPathsResponse | None:
    """Latency by request execution path.

     Summarizes retained, ordinary requests over the selected half-open window,
    limited to six hours and the newest 50,000 stored aggregates. Counts and
    percentiles weight each aggregate by its number of requests. Aggregated
    latency values use bucket upper bounds, including for budget comparisons.
    Older requests lacking execution evidence are counted as unknown. Observed
    wakes are distinct wake IDs shared by requests that waited for them.

    Args:
        slug (str):
        since (str | Unset):
        until (datetime.datetime | Unset):
        route (str | Unset):
        method (GetAppRequestExecutionPathsMethod | Unset):
        deployment_id (UUID | Unset):
        matched_minute (list[datetime.datetime] | Unset):
        budget_ms (int | Unset):  Default: 500.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RequestExecutionPathsResponse
    """

    return sync_detailed(
        slug=slug,
        client=client,
        since=since,
        until=until,
        route=route,
        method=method,
        deployment_id=deployment_id,
        matched_minute=matched_minute,
        budget_ms=budget_ms,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    since: str | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    route: str | Unset = UNSET,
    method: GetAppRequestExecutionPathsMethod | Unset = UNSET,
    deployment_id: UUID | Unset = UNSET,
    matched_minute: list[datetime.datetime] | Unset = UNSET,
    budget_ms: int | Unset = 500,
) -> Response[Problem | RequestExecutionPathsResponse]:
    """Latency by request execution path.

     Summarizes retained, ordinary requests over the selected half-open window,
    limited to six hours and the newest 50,000 stored aggregates. Counts and
    percentiles weight each aggregate by its number of requests. Aggregated
    latency values use bucket upper bounds, including for budget comparisons.
    Older requests lacking execution evidence are counted as unknown. Observed
    wakes are distinct wake IDs shared by requests that waited for them.

    Args:
        slug (str):
        since (str | Unset):
        until (datetime.datetime | Unset):
        route (str | Unset):
        method (GetAppRequestExecutionPathsMethod | Unset):
        deployment_id (UUID | Unset):
        matched_minute (list[datetime.datetime] | Unset):
        budget_ms (int | Unset):  Default: 500.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RequestExecutionPathsResponse]
    """

    kwargs = _get_kwargs(
        slug=slug,
        since=since,
        until=until,
        route=route,
        method=method,
        deployment_id=deployment_id,
        matched_minute=matched_minute,
        budget_ms=budget_ms,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    since: str | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    route: str | Unset = UNSET,
    method: GetAppRequestExecutionPathsMethod | Unset = UNSET,
    deployment_id: UUID | Unset = UNSET,
    matched_minute: list[datetime.datetime] | Unset = UNSET,
    budget_ms: int | Unset = 500,
) -> Problem | RequestExecutionPathsResponse | None:
    """Latency by request execution path.

     Summarizes retained, ordinary requests over the selected half-open window,
    limited to six hours and the newest 50,000 stored aggregates. Counts and
    percentiles weight each aggregate by its number of requests. Aggregated
    latency values use bucket upper bounds, including for budget comparisons.
    Older requests lacking execution evidence are counted as unknown. Observed
    wakes are distinct wake IDs shared by requests that waited for them.

    Args:
        slug (str):
        since (str | Unset):
        until (datetime.datetime | Unset):
        route (str | Unset):
        method (GetAppRequestExecutionPathsMethod | Unset):
        deployment_id (UUID | Unset):
        matched_minute (list[datetime.datetime] | Unset):
        budget_ms (int | Unset):  Default: 500.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RequestExecutionPathsResponse
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            since=since,
            until=until,
            route=route,
            method=method,
            deployment_id=deployment_id,
            matched_minute=matched_minute,
            budget_ms=budget_ms,
        )
    ).parsed
