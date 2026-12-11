from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.release_performance_snapshot import ReleasePerformanceSnapshot
from ...models.save_release_performance_snapshot_request import SaveReleasePerformanceSnapshotRequest
from ...types import Response


def _get_kwargs(
    slug: str,
    *,
    body: SaveReleasePerformanceSnapshotRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/release-performance-snapshots".format(
            slug=quote(str(slug), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ReleasePerformanceSnapshot | None:
    if response.status_code == 200:
        response_200 = ReleasePerformanceSnapshot.from_dict(response.json())

        return response_200

    if response.status_code == 201:
        response_201 = ReleasePerformanceSnapshot.from_dict(response.json())

        return response_201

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
) -> Response[Problem | ReleasePerformanceSnapshot]:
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
    body: SaveReleasePerformanceSnapshotRequest,
) -> Response[Problem | ReleasePerformanceSnapshot]:
    """Save an observed release comparison to history.

     Supply the comparison response and any trace comparison responses with their snapshot proofs intact.
    Identical evidence returns the existing snapshot.

    Args:
        slug (str):
        body (SaveReleasePerformanceSnapshotRequest): A release comparison and optional trace
            comparisons, with their snapshot proofs intact.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleasePerformanceSnapshot]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: SaveReleasePerformanceSnapshotRequest,
) -> Problem | ReleasePerformanceSnapshot | None:
    """Save an observed release comparison to history.

     Supply the comparison response and any trace comparison responses with their snapshot proofs intact.
    Identical evidence returns the existing snapshot.

    Args:
        slug (str):
        body (SaveReleasePerformanceSnapshotRequest): A release comparison and optional trace
            comparisons, with their snapshot proofs intact.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleasePerformanceSnapshot
    """

    return sync_detailed(
        slug=slug,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: SaveReleasePerformanceSnapshotRequest,
) -> Response[Problem | ReleasePerformanceSnapshot]:
    """Save an observed release comparison to history.

     Supply the comparison response and any trace comparison responses with their snapshot proofs intact.
    Identical evidence returns the existing snapshot.

    Args:
        slug (str):
        body (SaveReleasePerformanceSnapshotRequest): A release comparison and optional trace
            comparisons, with their snapshot proofs intact.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleasePerformanceSnapshot]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: SaveReleasePerformanceSnapshotRequest,
) -> Problem | ReleasePerformanceSnapshot | None:
    """Save an observed release comparison to history.

     Supply the comparison response and any trace comparison responses with their snapshot proofs intact.
    Identical evidence returns the existing snapshot.

    Args:
        slug (str):
        body (SaveReleasePerformanceSnapshotRequest): A release comparison and optional trace
            comparisons, with their snapshot proofs intact.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleasePerformanceSnapshot
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            body=body,
        )
    ).parsed
