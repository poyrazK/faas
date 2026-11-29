import datetime
from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.get_slow_routes_view import GetSlowRoutesView
from ...models.problem import Problem
from ...models.slow_routes_response import SlowRoutesResponse
from ...types import UNSET, Response, Unset


def _get_kwargs(
    *,
    view: GetSlowRoutesView | Unset = "recent",
    since: str | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    budget_ms: int | Unset = 500,
    org: str | Unset = UNSET,
    project: str | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_view: str | Unset = UNSET
    if not isinstance(view, Unset):
        json_view = view

    params["view"] = json_view

    params["since"] = since

    json_until: str | Unset = UNSET
    if not isinstance(until, Unset):
        json_until = until.isoformat()
    params["until"] = json_until

    params["budget_ms"] = budget_ms

    params["org"] = org

    params["project"] = project

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/analytics/slow-routes",
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | SlowRoutesResponse | None:
    if response.status_code == 200:
        response_200 = SlowRoutesResponse.from_dict(response.json())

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
) -> Response[Problem | SlowRoutesResponse]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
    view: GetSlowRoutesView | Unset = "recent",
    since: str | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    budget_ms: int | Unset = 500,
    org: str | Unset = UNSET,
    project: str | Unset = UNSET,
) -> Response[Problem | SlowRoutesResponse]:
    """Rank routes by requests over the latency budget.

     Surveys named production routes in the personal or active workspace
    for up to six hours. The ranking counts represented requests, including
    weighted telemetry aggregates. Aggregate latencies use bucket upper
    bounds. Each app contributes up to 5,000 of its newest retained
    aggregates and the workspace contributes up to 50,000. Returns up to 25
    routes by approximate breach count. Shared wakes are counted once per
    route among requests that exceeded the budget and waited on that wake.
    Regression impact compares the last two settled 24-hour windows from
    hourly rollups. Routes are ranked by the minimum estimated increase
    in over-budget requests after adjusting for traffic volume.

    Args:
        view (GetSlowRoutesView | Unset):  Default: 'recent'.
        since (str | Unset):  Default: '6h'.
        until (datetime.datetime | Unset):
        budget_ms (int | Unset):  Default: 500.
        org (str | Unset):
        project (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SlowRoutesResponse]
    """

    kwargs = _get_kwargs(
        view=view,
        since=since,
        until=until,
        budget_ms=budget_ms,
        org=org,
        project=project,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
    view: GetSlowRoutesView | Unset = "recent",
    since: str | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    budget_ms: int | Unset = 500,
    org: str | Unset = UNSET,
    project: str | Unset = UNSET,
) -> Problem | SlowRoutesResponse | None:
    """Rank routes by requests over the latency budget.

     Surveys named production routes in the personal or active workspace
    for up to six hours. The ranking counts represented requests, including
    weighted telemetry aggregates. Aggregate latencies use bucket upper
    bounds. Each app contributes up to 5,000 of its newest retained
    aggregates and the workspace contributes up to 50,000. Returns up to 25
    routes by approximate breach count. Shared wakes are counted once per
    route among requests that exceeded the budget and waited on that wake.
    Regression impact compares the last two settled 24-hour windows from
    hourly rollups. Routes are ranked by the minimum estimated increase
    in over-budget requests after adjusting for traffic volume.

    Args:
        view (GetSlowRoutesView | Unset):  Default: 'recent'.
        since (str | Unset):  Default: '6h'.
        until (datetime.datetime | Unset):
        budget_ms (int | Unset):  Default: 500.
        org (str | Unset):
        project (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SlowRoutesResponse
    """

    return sync_detailed(
        client=client,
        view=view,
        since=since,
        until=until,
        budget_ms=budget_ms,
        org=org,
        project=project,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    view: GetSlowRoutesView | Unset = "recent",
    since: str | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    budget_ms: int | Unset = 500,
    org: str | Unset = UNSET,
    project: str | Unset = UNSET,
) -> Response[Problem | SlowRoutesResponse]:
    """Rank routes by requests over the latency budget.

     Surveys named production routes in the personal or active workspace
    for up to six hours. The ranking counts represented requests, including
    weighted telemetry aggregates. Aggregate latencies use bucket upper
    bounds. Each app contributes up to 5,000 of its newest retained
    aggregates and the workspace contributes up to 50,000. Returns up to 25
    routes by approximate breach count. Shared wakes are counted once per
    route among requests that exceeded the budget and waited on that wake.
    Regression impact compares the last two settled 24-hour windows from
    hourly rollups. Routes are ranked by the minimum estimated increase
    in over-budget requests after adjusting for traffic volume.

    Args:
        view (GetSlowRoutesView | Unset):  Default: 'recent'.
        since (str | Unset):  Default: '6h'.
        until (datetime.datetime | Unset):
        budget_ms (int | Unset):  Default: 500.
        org (str | Unset):
        project (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SlowRoutesResponse]
    """

    kwargs = _get_kwargs(
        view=view,
        since=since,
        until=until,
        budget_ms=budget_ms,
        org=org,
        project=project,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    view: GetSlowRoutesView | Unset = "recent",
    since: str | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    budget_ms: int | Unset = 500,
    org: str | Unset = UNSET,
    project: str | Unset = UNSET,
) -> Problem | SlowRoutesResponse | None:
    """Rank routes by requests over the latency budget.

     Surveys named production routes in the personal or active workspace
    for up to six hours. The ranking counts represented requests, including
    weighted telemetry aggregates. Aggregate latencies use bucket upper
    bounds. Each app contributes up to 5,000 of its newest retained
    aggregates and the workspace contributes up to 50,000. Returns up to 25
    routes by approximate breach count. Shared wakes are counted once per
    route among requests that exceeded the budget and waited on that wake.
    Regression impact compares the last two settled 24-hour windows from
    hourly rollups. Routes are ranked by the minimum estimated increase
    in over-budget requests after adjusting for traffic volume.

    Args:
        view (GetSlowRoutesView | Unset):  Default: 'recent'.
        since (str | Unset):  Default: '6h'.
        until (datetime.datetime | Unset):
        budget_ms (int | Unset):  Default: 500.
        org (str | Unset):
        project (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SlowRoutesResponse
    """

    return (
        await asyncio_detailed(
            client=client,
            view=view,
            since=since,
            until=until,
            budget_ms=budget_ms,
            org=org,
            project=project,
        )
    ).parsed
