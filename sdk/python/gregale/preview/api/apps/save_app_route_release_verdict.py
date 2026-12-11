import datetime
from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.route_release_verdict_snapshot import RouteReleaseVerdictSnapshot
from ...models.save_app_route_release_verdict_scope import (
    SaveAppRouteReleaseVerdictScope,
)
from ...models.save_route_release_verdict_request import SaveRouteReleaseVerdictRequest
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    body: SaveRouteReleaseVerdictRequest,
    method: str,
    path: str,
    since: datetime.datetime,
    until: datetime.datetime,
    environment: str | Unset = UNSET,
    scope: SaveAppRouteReleaseVerdictScope | Unset = UNSET,
    baseline: UUID,
    candidate: UUID,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    params: dict[str, Any] = {}

    params["method"] = method

    params["path"] = path

    json_since = since.isoformat()
    params["since"] = json_since

    json_until = until.isoformat()
    params["until"] = json_until

    params["environment"] = environment

    json_scope: str | Unset = UNSET
    if not isinstance(scope, Unset):
        json_scope = scope

    params["scope"] = json_scope

    json_baseline = str(baseline)
    params["baseline"] = json_baseline

    json_candidate = str(candidate)
    params["candidate"] = json_candidate

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/routes/verdicts".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | RouteReleaseVerdictSnapshot | None:
    if response.status_code == 200:
        response_200 = RouteReleaseVerdictSnapshot.from_dict(response.json())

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
) -> Response[Problem | RouteReleaseVerdictSnapshot]:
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
    body: SaveRouteReleaseVerdictRequest,
    method: str,
    path: str,
    since: datetime.datetime,
    until: datetime.datetime,
    environment: str | Unset = UNSET,
    scope: SaveAppRouteReleaseVerdictScope | Unset = UNSET,
    baseline: UUID,
    candidate: UUID,
) -> Response[Problem | RouteReleaseVerdictSnapshot]:
    """Save the exact verdict for a candidate release.

     Save a settled comparison using its evidence digest and exact time bounds. Repeated saves return the
    original record. Changed or expired evidence returns a conflict.

    Args:
        slug (str):
        method (str):
        path (str):
        since (datetime.datetime):
        until (datetime.datetime):
        environment (str | Unset):
        scope (SaveAppRouteReleaseVerdictScope | Unset):
        baseline (UUID):
        candidate (UUID):
        body (SaveRouteReleaseVerdictRequest): Digest returned by the exact settled comparison to
            save.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RouteReleaseVerdictSnapshot]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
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
    body: SaveRouteReleaseVerdictRequest,
    method: str,
    path: str,
    since: datetime.datetime,
    until: datetime.datetime,
    environment: str | Unset = UNSET,
    scope: SaveAppRouteReleaseVerdictScope | Unset = UNSET,
    baseline: UUID,
    candidate: UUID,
) -> Problem | RouteReleaseVerdictSnapshot | None:
    """Save the exact verdict for a candidate release.

     Save a settled comparison using its evidence digest and exact time bounds. Repeated saves return the
    original record. Changed or expired evidence returns a conflict.

    Args:
        slug (str):
        method (str):
        path (str):
        since (datetime.datetime):
        until (datetime.datetime):
        environment (str | Unset):
        scope (SaveAppRouteReleaseVerdictScope | Unset):
        baseline (UUID):
        candidate (UUID):
        body (SaveRouteReleaseVerdictRequest): Digest returned by the exact settled comparison to
            save.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RouteReleaseVerdictSnapshot
    """

    return sync_detailed(
        slug=slug,
        client=client,
        body=body,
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
    body: SaveRouteReleaseVerdictRequest,
    method: str,
    path: str,
    since: datetime.datetime,
    until: datetime.datetime,
    environment: str | Unset = UNSET,
    scope: SaveAppRouteReleaseVerdictScope | Unset = UNSET,
    baseline: UUID,
    candidate: UUID,
) -> Response[Problem | RouteReleaseVerdictSnapshot]:
    """Save the exact verdict for a candidate release.

     Save a settled comparison using its evidence digest and exact time bounds. Repeated saves return the
    original record. Changed or expired evidence returns a conflict.

    Args:
        slug (str):
        method (str):
        path (str):
        since (datetime.datetime):
        until (datetime.datetime):
        environment (str | Unset):
        scope (SaveAppRouteReleaseVerdictScope | Unset):
        baseline (UUID):
        candidate (UUID):
        body (SaveRouteReleaseVerdictRequest): Digest returned by the exact settled comparison to
            save.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RouteReleaseVerdictSnapshot]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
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
    body: SaveRouteReleaseVerdictRequest,
    method: str,
    path: str,
    since: datetime.datetime,
    until: datetime.datetime,
    environment: str | Unset = UNSET,
    scope: SaveAppRouteReleaseVerdictScope | Unset = UNSET,
    baseline: UUID,
    candidate: UUID,
) -> Problem | RouteReleaseVerdictSnapshot | None:
    """Save the exact verdict for a candidate release.

     Save a settled comparison using its evidence digest and exact time bounds. Repeated saves return the
    original record. Changed or expired evidence returns a conflict.

    Args:
        slug (str):
        method (str):
        path (str):
        since (datetime.datetime):
        until (datetime.datetime):
        environment (str | Unset):
        scope (SaveAppRouteReleaseVerdictScope | Unset):
        baseline (UUID):
        candidate (UUID):
        body (SaveRouteReleaseVerdictRequest): Digest returned by the exact settled comparison to
            save.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RouteReleaseVerdictSnapshot
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            body=body,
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
