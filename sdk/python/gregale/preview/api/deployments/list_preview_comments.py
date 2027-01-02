from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.list_preview_comments_state import ListPreviewCommentsState
from ...models.preview_comment_list import PreviewCommentList
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    pull_request: int | Unset = UNSET,
    state: ListPreviewCommentsState | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["pull_request"] = pull_request

    json_state: str | Unset = UNSET
    if not isinstance(state, Unset):
        json_state = state

    params["state"] = json_state

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/preview-comments".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PreviewCommentList | Problem | None:
    if response.status_code == 200:
        response_200 = PreviewCommentList.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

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
) -> Response[PreviewCommentList | Problem]:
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
    pull_request: int | Unset = UNSET,
    state: ListPreviewCommentsState | Unset = UNSET,
) -> Response[PreviewCommentList | Problem]:
    """List reviewers' comments on an app's previews.

     The newest 200, newest first.

    Args:
        slug (str):
        pull_request (int | Unset):
        state (ListPreviewCommentsState | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewCommentList | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        pull_request=pull_request,
        state=state,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    pull_request: int | Unset = UNSET,
    state: ListPreviewCommentsState | Unset = UNSET,
) -> PreviewCommentList | Problem | None:
    """List reviewers' comments on an app's previews.

     The newest 200, newest first.

    Args:
        slug (str):
        pull_request (int | Unset):
        state (ListPreviewCommentsState | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewCommentList | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        pull_request=pull_request,
        state=state,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    pull_request: int | Unset = UNSET,
    state: ListPreviewCommentsState | Unset = UNSET,
) -> Response[PreviewCommentList | Problem]:
    """List reviewers' comments on an app's previews.

     The newest 200, newest first.

    Args:
        slug (str):
        pull_request (int | Unset):
        state (ListPreviewCommentsState | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewCommentList | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        pull_request=pull_request,
        state=state,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    pull_request: int | Unset = UNSET,
    state: ListPreviewCommentsState | Unset = UNSET,
) -> PreviewCommentList | Problem | None:
    """List reviewers' comments on an app's previews.

     The newest 200, newest first.

    Args:
        slug (str):
        pull_request (int | Unset):
        state (ListPreviewCommentsState | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewCommentList | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            pull_request=pull_request,
            state=state,
        )
    ).parsed
