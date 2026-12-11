from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.list_app_route_release_reviews_scope import (
    ListAppRouteReleaseReviewsScope,
)
from ...models.problem import Problem
from ...models.route_release_review_snapshot_page import RouteReleaseReviewSnapshotPage
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    id: UUID,
    *,
    environment: str | Unset = UNSET,
    scope: ListAppRouteReleaseReviewsScope | Unset = UNSET,
    before: str | Unset = UNSET,
    evidence_sha256: str | Unset = UNSET,
    environment_id: UUID | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["environment"] = environment

    json_scope: str | Unset = UNSET
    if not isinstance(scope, Unset):
        json_scope = scope

    params["scope"] = json_scope

    params["before"] = before

    params["evidence_sha256"] = evidence_sha256

    json_environment_id: str | Unset = UNSET
    if not isinstance(environment_id, Unset):
        json_environment_id = str(environment_id)
    params["environment_id"] = json_environment_id

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/deployments/{id}/route-reviews".format(
            slug=quote(str(slug), safe=""),
            id=quote(str(id), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | RouteReleaseReviewSnapshotPage | None:
    if response.status_code == 200:
        response_200 = RouteReleaseReviewSnapshotPage.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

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
) -> Response[Problem | RouteReleaseReviewSnapshotPage]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    environment: str | Unset = UNSET,
    scope: ListAppRouteReleaseReviewsScope | Unset = UNSET,
    before: str | Unset = UNSET,
    evidence_sha256: str | Unset = UNSET,
    environment_id: UUID | Unset = UNSET,
) -> Response[Problem | RouteReleaseReviewSnapshotPage]:
    """List saved budgeted route reviews for a candidate release.

     Select an environment or scope=default to read the candidate's saved reviews for that scope. To read
    one review from its original environment, including after deletion, use environment_id and
    evidence_sha256.

    Args:
        slug (str):
        id (UUID):
        environment (str | Unset):
        scope (ListAppRouteReleaseReviewsScope | Unset):
        before (str | Unset):
        evidence_sha256 (str | Unset):
        environment_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RouteReleaseReviewSnapshotPage]
    """

    kwargs = _get_kwargs(
        slug=slug,
        id=id,
        environment=environment,
        scope=scope,
        before=before,
        evidence_sha256=evidence_sha256,
        environment_id=environment_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    environment: str | Unset = UNSET,
    scope: ListAppRouteReleaseReviewsScope | Unset = UNSET,
    before: str | Unset = UNSET,
    evidence_sha256: str | Unset = UNSET,
    environment_id: UUID | Unset = UNSET,
) -> Problem | RouteReleaseReviewSnapshotPage | None:
    """List saved budgeted route reviews for a candidate release.

     Select an environment or scope=default to read the candidate's saved reviews for that scope. To read
    one review from its original environment, including after deletion, use environment_id and
    evidence_sha256.

    Args:
        slug (str):
        id (UUID):
        environment (str | Unset):
        scope (ListAppRouteReleaseReviewsScope | Unset):
        before (str | Unset):
        evidence_sha256 (str | Unset):
        environment_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RouteReleaseReviewSnapshotPage
    """

    return sync_detailed(
        slug=slug,
        id=id,
        client=client,
        environment=environment,
        scope=scope,
        before=before,
        evidence_sha256=evidence_sha256,
        environment_id=environment_id,
    ).parsed


async def asyncio_detailed(
    slug: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    environment: str | Unset = UNSET,
    scope: ListAppRouteReleaseReviewsScope | Unset = UNSET,
    before: str | Unset = UNSET,
    evidence_sha256: str | Unset = UNSET,
    environment_id: UUID | Unset = UNSET,
) -> Response[Problem | RouteReleaseReviewSnapshotPage]:
    """List saved budgeted route reviews for a candidate release.

     Select an environment or scope=default to read the candidate's saved reviews for that scope. To read
    one review from its original environment, including after deletion, use environment_id and
    evidence_sha256.

    Args:
        slug (str):
        id (UUID):
        environment (str | Unset):
        scope (ListAppRouteReleaseReviewsScope | Unset):
        before (str | Unset):
        evidence_sha256 (str | Unset):
        environment_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RouteReleaseReviewSnapshotPage]
    """

    kwargs = _get_kwargs(
        slug=slug,
        id=id,
        environment=environment,
        scope=scope,
        before=before,
        evidence_sha256=evidence_sha256,
        environment_id=environment_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    environment: str | Unset = UNSET,
    scope: ListAppRouteReleaseReviewsScope | Unset = UNSET,
    before: str | Unset = UNSET,
    evidence_sha256: str | Unset = UNSET,
    environment_id: UUID | Unset = UNSET,
) -> Problem | RouteReleaseReviewSnapshotPage | None:
    """List saved budgeted route reviews for a candidate release.

     Select an environment or scope=default to read the candidate's saved reviews for that scope. To read
    one review from its original environment, including after deletion, use environment_id and
    evidence_sha256.

    Args:
        slug (str):
        id (UUID):
        environment (str | Unset):
        scope (ListAppRouteReleaseReviewsScope | Unset):
        before (str | Unset):
        evidence_sha256 (str | Unset):
        environment_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RouteReleaseReviewSnapshotPage
    """

    return (
        await asyncio_detailed(
            slug=slug,
            id=id,
            client=client,
            environment=environment,
            scope=scope,
            before=before,
            evidence_sha256=evidence_sha256,
            environment_id=environment_id,
        )
    ).parsed
