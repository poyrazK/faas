from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.list_app_release_performance_snapshots_view import (
    ListAppReleasePerformanceSnapshotsView,
)
from ...models.problem import Problem
from ...models.release_performance_snapshot_list import ReleasePerformanceSnapshotList
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    deployment_id: UUID,
    before: UUID | Unset = UNSET,
    view: ListAppReleasePerformanceSnapshotsView | Unset = UNSET,
    after: UUID | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_deployment_id = str(deployment_id)
    params["deployment_id"] = json_deployment_id

    json_before: str | Unset = UNSET
    if not isinstance(before, Unset):
        json_before = str(before)
    params["before"] = json_before

    json_view: str | Unset = UNSET
    if not isinstance(view, Unset):
        json_view = view

    params["view"] = json_view

    json_after: str | Unset = UNSET
    if not isinstance(after, Unset):
        json_after = str(after)
    params["after"] = json_after

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/release-performance-snapshots".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ReleasePerformanceSnapshotList | None:
    if response.status_code == 200:
        response_200 = ReleasePerformanceSnapshotList.from_dict(response.json())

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

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ReleasePerformanceSnapshotList]:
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
    deployment_id: UUID,
    before: UUID | Unset = UNSET,
    view: ListAppReleasePerformanceSnapshotsView | Unset = UNSET,
    after: UUID | Unset = UNSET,
) -> Response[Problem | ReleasePerformanceSnapshotList]:
    """List saved comparisons for a release.

     The default view lists saved snapshots newest first. Select rollout_stages for recorded stages in
    start order, including capture status and links to saved snapshots.

    Args:
        slug (str):
        deployment_id (UUID):
        before (UUID | Unset):
        view (ListAppReleasePerformanceSnapshotsView | Unset):
        after (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleasePerformanceSnapshotList]
    """

    kwargs = _get_kwargs(
        slug=slug,
        deployment_id=deployment_id,
        before=before,
        view=view,
        after=after,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    deployment_id: UUID,
    before: UUID | Unset = UNSET,
    view: ListAppReleasePerformanceSnapshotsView | Unset = UNSET,
    after: UUID | Unset = UNSET,
) -> Problem | ReleasePerformanceSnapshotList | None:
    """List saved comparisons for a release.

     The default view lists saved snapshots newest first. Select rollout_stages for recorded stages in
    start order, including capture status and links to saved snapshots.

    Args:
        slug (str):
        deployment_id (UUID):
        before (UUID | Unset):
        view (ListAppReleasePerformanceSnapshotsView | Unset):
        after (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleasePerformanceSnapshotList
    """

    return sync_detailed(
        slug=slug,
        client=client,
        deployment_id=deployment_id,
        before=before,
        view=view,
        after=after,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    deployment_id: UUID,
    before: UUID | Unset = UNSET,
    view: ListAppReleasePerformanceSnapshotsView | Unset = UNSET,
    after: UUID | Unset = UNSET,
) -> Response[Problem | ReleasePerformanceSnapshotList]:
    """List saved comparisons for a release.

     The default view lists saved snapshots newest first. Select rollout_stages for recorded stages in
    start order, including capture status and links to saved snapshots.

    Args:
        slug (str):
        deployment_id (UUID):
        before (UUID | Unset):
        view (ListAppReleasePerformanceSnapshotsView | Unset):
        after (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleasePerformanceSnapshotList]
    """

    kwargs = _get_kwargs(
        slug=slug,
        deployment_id=deployment_id,
        before=before,
        view=view,
        after=after,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    deployment_id: UUID,
    before: UUID | Unset = UNSET,
    view: ListAppReleasePerformanceSnapshotsView | Unset = UNSET,
    after: UUID | Unset = UNSET,
) -> Problem | ReleasePerformanceSnapshotList | None:
    """List saved comparisons for a release.

     The default view lists saved snapshots newest first. Select rollout_stages for recorded stages in
    start order, including capture status and links to saved snapshots.

    Args:
        slug (str):
        deployment_id (UUID):
        before (UUID | Unset):
        view (ListAppReleasePerformanceSnapshotsView | Unset):
        after (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleasePerformanceSnapshotList
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            deployment_id=deployment_id,
            before=before,
            view=view,
            after=after,
        )
    ).parsed
