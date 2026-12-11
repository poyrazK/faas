import datetime
from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.get_app_route_releases_scope import GetAppRouteReleasesScope
from ...models.problem import Problem
from ...models.route_release_traffic import RouteReleaseTraffic
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    method: str,
    path: str,
    since: str | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    environment: str | Unset = UNSET,
    scope: GetAppRouteReleasesScope | Unset = UNSET,
    baseline: UUID | Unset = UNSET,
    candidate: UUID | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["method"] = method

    params["path"] = path

    params["since"] = since

    json_until: str | Unset = UNSET
    if not isinstance(until, Unset):
        json_until = until.isoformat()
    params["until"] = json_until

    params["environment"] = environment

    json_scope: str | Unset = UNSET
    if not isinstance(scope, Unset):
        json_scope = scope

    params["scope"] = json_scope

    json_baseline: str | Unset = UNSET
    if not isinstance(baseline, Unset):
        json_baseline = str(baseline)
    params["baseline"] = json_baseline

    json_candidate: str | Unset = UNSET
    if not isinstance(candidate, Unset):
        json_candidate = str(candidate)
    params["candidate"] = json_candidate

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/routes/releases".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | RouteReleaseTraffic | None:
    if response.status_code == 200:
        response_200 = RouteReleaseTraffic.from_dict(response.json())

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
) -> Response[Problem | RouteReleaseTraffic]:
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
    method: str,
    path: str,
    since: str | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    environment: str | Unset = UNSET,
    scope: GetAppRouteReleasesScope | Unset = UNSET,
    baseline: UUID | Unset = UNSET,
    candidate: UUID | Unset = UNSET,
) -> Response[Problem | RouteReleaseTraffic]:
    """List scoped release markers and compare exact route traffic by deployment.

     Requires environment or scope=default. With two deployment IDs, reads the same settled window for
    both releases in that environment. The effective window contains only complete, settled UTC minutes
    inside the requested bounds. Error rate and p95 are omitted when their sample is too small.

    Args:
        slug (str):
        method (str):
        path (str):
        since (str | Unset):
        until (datetime.datetime | Unset):
        environment (str | Unset):
        scope (GetAppRouteReleasesScope | Unset):
        baseline (UUID | Unset):
        candidate (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RouteReleaseTraffic]
    """

    kwargs = _get_kwargs(
        slug=slug,
        method=method,
        path=path,
        since=since,
        until=until,
        environment=environment,
        scope=scope,
        baseline=baseline,
        candidate=candidate,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    method: str,
    path: str,
    since: str | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    environment: str | Unset = UNSET,
    scope: GetAppRouteReleasesScope | Unset = UNSET,
    baseline: UUID | Unset = UNSET,
    candidate: UUID | Unset = UNSET,
) -> Problem | RouteReleaseTraffic | None:
    """List scoped release markers and compare exact route traffic by deployment.

     Requires environment or scope=default. With two deployment IDs, reads the same settled window for
    both releases in that environment. The effective window contains only complete, settled UTC minutes
    inside the requested bounds. Error rate and p95 are omitted when their sample is too small.

    Args:
        slug (str):
        method (str):
        path (str):
        since (str | Unset):
        until (datetime.datetime | Unset):
        environment (str | Unset):
        scope (GetAppRouteReleasesScope | Unset):
        baseline (UUID | Unset):
        candidate (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RouteReleaseTraffic
    """

    return sync_detailed(
        slug=slug,
        client=client,
        method=method,
        path=path,
        since=since,
        until=until,
        environment=environment,
        scope=scope,
        baseline=baseline,
        candidate=candidate,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    method: str,
    path: str,
    since: str | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    environment: str | Unset = UNSET,
    scope: GetAppRouteReleasesScope | Unset = UNSET,
    baseline: UUID | Unset = UNSET,
    candidate: UUID | Unset = UNSET,
) -> Response[Problem | RouteReleaseTraffic]:
    """List scoped release markers and compare exact route traffic by deployment.

     Requires environment or scope=default. With two deployment IDs, reads the same settled window for
    both releases in that environment. The effective window contains only complete, settled UTC minutes
    inside the requested bounds. Error rate and p95 are omitted when their sample is too small.

    Args:
        slug (str):
        method (str):
        path (str):
        since (str | Unset):
        until (datetime.datetime | Unset):
        environment (str | Unset):
        scope (GetAppRouteReleasesScope | Unset):
        baseline (UUID | Unset):
        candidate (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RouteReleaseTraffic]
    """

    kwargs = _get_kwargs(
        slug=slug,
        method=method,
        path=path,
        since=since,
        until=until,
        environment=environment,
        scope=scope,
        baseline=baseline,
        candidate=candidate,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    method: str,
    path: str,
    since: str | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    environment: str | Unset = UNSET,
    scope: GetAppRouteReleasesScope | Unset = UNSET,
    baseline: UUID | Unset = UNSET,
    candidate: UUID | Unset = UNSET,
) -> Problem | RouteReleaseTraffic | None:
    """List scoped release markers and compare exact route traffic by deployment.

     Requires environment or scope=default. With two deployment IDs, reads the same settled window for
    both releases in that environment. The effective window contains only complete, settled UTC minutes
    inside the requested bounds. Error rate and p95 are omitted when their sample is too small.

    Args:
        slug (str):
        method (str):
        path (str):
        since (str | Unset):
        until (datetime.datetime | Unset):
        environment (str | Unset):
        scope (GetAppRouteReleasesScope | Unset):
        baseline (UUID | Unset):
        candidate (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RouteReleaseTraffic
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            method=method,
            path=path,
            since=since,
            until=until,
            environment=environment,
            scope=scope,
            baseline=baseline,
            candidate=candidate,
        )
    ).parsed
