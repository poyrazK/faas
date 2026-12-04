from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.get_app_route_release_review_window_scope import (
    GetAppRouteReleaseReviewWindowScope,
)
from ...models.problem import Problem
from ...models.route_release_review_window import RouteReleaseReviewWindow
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    id: UUID,
    *,
    environment: str | Unset = UNSET,
    scope: GetAppRouteReleaseReviewWindowScope | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["environment"] = environment

    json_scope: str | Unset = UNSET
    if not isinstance(scope, Unset):
        json_scope = scope

    params["scope"] = json_scope

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/deployments/{id}/route-review-window".format(
            slug=quote(str(slug), safe=""),
            id=quote(str(id), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | RouteReleaseReviewWindow | None:
    if response.status_code == 200:
        response_200 = RouteReleaseReviewWindow.from_dict(response.json())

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
) -> Response[Problem | RouteReleaseReviewWindow]:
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
    scope: GetAppRouteReleaseReviewWindowScope | Unset = UNSET,
) -> Response[Problem | RouteReleaseReviewWindow]:
    """Prepare a closed canary window for a route review.

     Select an environment or scope=default. Gregale uses retained requests attributed to the candidate
    and one baseline in whole shared minutes of the closed rollout. The bounds and baseline are returned
    when a unique comparison is ready. The review evaluates evidence sufficiency for each budgeted
    route.

    Args:
        slug (str):
        id (UUID):
        environment (str | Unset):
        scope (GetAppRouteReleaseReviewWindowScope | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RouteReleaseReviewWindow]
    """

    kwargs = _get_kwargs(
        slug=slug,
        id=id,
        environment=environment,
        scope=scope,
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
    scope: GetAppRouteReleaseReviewWindowScope | Unset = UNSET,
) -> Problem | RouteReleaseReviewWindow | None:
    """Prepare a closed canary window for a route review.

     Select an environment or scope=default. Gregale uses retained requests attributed to the candidate
    and one baseline in whole shared minutes of the closed rollout. The bounds and baseline are returned
    when a unique comparison is ready. The review evaluates evidence sufficiency for each budgeted
    route.

    Args:
        slug (str):
        id (UUID):
        environment (str | Unset):
        scope (GetAppRouteReleaseReviewWindowScope | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RouteReleaseReviewWindow
    """

    return sync_detailed(
        slug=slug,
        id=id,
        client=client,
        environment=environment,
        scope=scope,
    ).parsed


async def asyncio_detailed(
    slug: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    environment: str | Unset = UNSET,
    scope: GetAppRouteReleaseReviewWindowScope | Unset = UNSET,
) -> Response[Problem | RouteReleaseReviewWindow]:
    """Prepare a closed canary window for a route review.

     Select an environment or scope=default. Gregale uses retained requests attributed to the candidate
    and one baseline in whole shared minutes of the closed rollout. The bounds and baseline are returned
    when a unique comparison is ready. The review evaluates evidence sufficiency for each budgeted
    route.

    Args:
        slug (str):
        id (UUID):
        environment (str | Unset):
        scope (GetAppRouteReleaseReviewWindowScope | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RouteReleaseReviewWindow]
    """

    kwargs = _get_kwargs(
        slug=slug,
        id=id,
        environment=environment,
        scope=scope,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    environment: str | Unset = UNSET,
    scope: GetAppRouteReleaseReviewWindowScope | Unset = UNSET,
) -> Problem | RouteReleaseReviewWindow | None:
    """Prepare a closed canary window for a route review.

     Select an environment or scope=default. Gregale uses retained requests attributed to the candidate
    and one baseline in whole shared minutes of the closed rollout. The bounds and baseline are returned
    when a unique comparison is ready. The review evaluates evidence sufficiency for each budgeted
    route.

    Args:
        slug (str):
        id (UUID):
        environment (str | Unset):
        scope (GetAppRouteReleaseReviewWindowScope | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RouteReleaseReviewWindow
    """

    return (
        await asyncio_detailed(
            slug=slug,
            id=id,
            client=client,
            environment=environment,
            scope=scope,
        )
    ).parsed
