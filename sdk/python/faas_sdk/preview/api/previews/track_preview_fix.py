from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.preview_fix_tracking_options import PreviewFixTrackingOptions
from ...models.preview_fix_tracking_response import PreviewFixTrackingResponse
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    preview: str,
    id: UUID,
    commit: str,
    *,
    body: PreviewFixTrackingOptions | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/apps/{slug}/preview-fix-tracks/{preview}/{id}/{commit}".format(
            slug=quote(str(slug), safe=""),
            preview=quote(str(preview), safe=""),
            id=quote(str(id), safe=""),
            commit=quote(str(commit), safe=""),
        ),
    }

    if not isinstance(body, Unset):
        _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PreviewFixTrackingResponse | Problem | None:
    if response.status_code == 200:
        response_200 = PreviewFixTrackingResponse.from_dict(response.json())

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

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[PreviewFixTrackingResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    preview: str,
    id: UUID,
    commit: str,
    *,
    client: AuthenticatedClient | Client,
    body: PreviewFixTrackingOptions | Unset = UNSET,
) -> Response[PreviewFixTrackingResponse | Problem]:
    """Track the first preview deployment of an exact fix commit.

     Requires deploy access to the parent app. Repeating the request returns the existing selection. With
    explicit publication approval, Gregale queues an update to the existing GitHub preview check after
    the selected release verifies and while it remains current.

    Args:
        slug (str):
        preview (str):
        id (UUID):
        commit (str):
        body (PreviewFixTrackingOptions | Unset): Select which recorded preview failure and
            proposed fix to track.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewFixTrackingResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        preview=preview,
        id=id,
        commit=commit,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    preview: str,
    id: UUID,
    commit: str,
    *,
    client: AuthenticatedClient | Client,
    body: PreviewFixTrackingOptions | Unset = UNSET,
) -> PreviewFixTrackingResponse | Problem | None:
    """Track the first preview deployment of an exact fix commit.

     Requires deploy access to the parent app. Repeating the request returns the existing selection. With
    explicit publication approval, Gregale queues an update to the existing GitHub preview check after
    the selected release verifies and while it remains current.

    Args:
        slug (str):
        preview (str):
        id (UUID):
        commit (str):
        body (PreviewFixTrackingOptions | Unset): Select which recorded preview failure and
            proposed fix to track.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewFixTrackingResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        preview=preview,
        id=id,
        commit=commit,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    preview: str,
    id: UUID,
    commit: str,
    *,
    client: AuthenticatedClient | Client,
    body: PreviewFixTrackingOptions | Unset = UNSET,
) -> Response[PreviewFixTrackingResponse | Problem]:
    """Track the first preview deployment of an exact fix commit.

     Requires deploy access to the parent app. Repeating the request returns the existing selection. With
    explicit publication approval, Gregale queues an update to the existing GitHub preview check after
    the selected release verifies and while it remains current.

    Args:
        slug (str):
        preview (str):
        id (UUID):
        commit (str):
        body (PreviewFixTrackingOptions | Unset): Select which recorded preview failure and
            proposed fix to track.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewFixTrackingResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        preview=preview,
        id=id,
        commit=commit,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    preview: str,
    id: UUID,
    commit: str,
    *,
    client: AuthenticatedClient | Client,
    body: PreviewFixTrackingOptions | Unset = UNSET,
) -> PreviewFixTrackingResponse | Problem | None:
    """Track the first preview deployment of an exact fix commit.

     Requires deploy access to the parent app. Repeating the request returns the existing selection. With
    explicit publication approval, Gregale queues an update to the existing GitHub preview check after
    the selected release verifies and while it remains current.

    Args:
        slug (str):
        preview (str):
        id (UUID):
        commit (str):
        body (PreviewFixTrackingOptions | Unset): Select which recorded preview failure and
            proposed fix to track.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewFixTrackingResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            preview=preview,
            id=id,
            commit=commit,
            client=client,
            body=body,
        )
    ).parsed
