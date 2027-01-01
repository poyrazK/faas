from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.create_preview_comment_link_request import CreatePreviewCommentLinkRequest
from ...models.preview_comment_link import PreviewCommentLink
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    *,
    body: CreatePreviewCommentLinkRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/preview-comment-links".format(
            slug=quote(str(slug), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PreviewCommentLink | Problem | None:
    if response.status_code == 201:
        response_201 = PreviewCommentLink.from_dict(response.json())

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
) -> Response[PreviewCommentLink | Problem]:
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
    body: CreatePreviewCommentLinkRequest,
) -> Response[PreviewCommentLink | Problem]:
    """Make a link for your own comments on a preview.

     Opens the newest release the pull request's preview serves. Comments appear under the caller's name.
    Works for 7 days while that release serves. 409 `preview_not_serving` without a ready preview, and
    `preview_comments_closed` when browsers cannot open it.

    Args:
        slug (str):
        body (CreatePreviewCommentLinkRequest): The pull request whose preview to comment on.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewCommentLink | Problem]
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
    body: CreatePreviewCommentLinkRequest,
) -> PreviewCommentLink | Problem | None:
    """Make a link for your own comments on a preview.

     Opens the newest release the pull request's preview serves. Comments appear under the caller's name.
    Works for 7 days while that release serves. 409 `preview_not_serving` without a ready preview, and
    `preview_comments_closed` when browsers cannot open it.

    Args:
        slug (str):
        body (CreatePreviewCommentLinkRequest): The pull request whose preview to comment on.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewCommentLink | Problem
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
    body: CreatePreviewCommentLinkRequest,
) -> Response[PreviewCommentLink | Problem]:
    """Make a link for your own comments on a preview.

     Opens the newest release the pull request's preview serves. Comments appear under the caller's name.
    Works for 7 days while that release serves. 409 `preview_not_serving` without a ready preview, and
    `preview_comments_closed` when browsers cannot open it.

    Args:
        slug (str):
        body (CreatePreviewCommentLinkRequest): The pull request whose preview to comment on.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewCommentLink | Problem]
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
    body: CreatePreviewCommentLinkRequest,
) -> PreviewCommentLink | Problem | None:
    """Make a link for your own comments on a preview.

     Opens the newest release the pull request's preview serves. Comments appear under the caller's name.
    Works for 7 days while that release serves. 409 `preview_not_serving` without a ready preview, and
    `preview_comments_closed` when browsers cannot open it.

    Args:
        slug (str):
        body (CreatePreviewCommentLinkRequest): The pull request whose preview to comment on.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewCommentLink | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            body=body,
        )
    ).parsed
