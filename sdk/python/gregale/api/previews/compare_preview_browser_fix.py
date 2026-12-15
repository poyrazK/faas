from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.preview_browser_fix_comparison import PreviewBrowserFixComparison
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    id: UUID,
    *,
    fix_commit_sha: str | Unset = UNSET,
    fix_browser_check_id: UUID | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["fix_commit_sha"] = fix_commit_sha

    json_fix_browser_check_id: str | Unset = UNSET
    if not isinstance(fix_browser_check_id, Unset):
        json_fix_browser_check_id = str(fix_browser_check_id)
    params["fix_browser_check_id"] = json_fix_browser_check_id

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/preview/{slug}/browser-checks/{id}/compare".format(
            slug=quote(str(slug), safe=""),
            id=quote(str(id), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PreviewBrowserFixComparison | Problem | None:
    if response.status_code == 200:
        response_200 = PreviewBrowserFixComparison.from_dict(response.json())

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
) -> Response[PreviewBrowserFixComparison | Problem]:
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
    fix_commit_sha: str | Unset = UNSET,
    fix_browser_check_id: UUID | Unset = UNSET,
) -> Response[PreviewBrowserFixComparison | Problem]:
    """Compare a failed required browser check with a fix run.

     Select the first later run for a fix commit or reopen an exact run.
    Returns a pending result while waiting and pins both checks and their
    workload deployments once a candidate is available.

    Args:
        slug (str):
        id (UUID):
        fix_commit_sha (str | Unset):
        fix_browser_check_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewBrowserFixComparison | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        id=id,
        fix_commit_sha=fix_commit_sha,
        fix_browser_check_id=fix_browser_check_id,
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
    fix_commit_sha: str | Unset = UNSET,
    fix_browser_check_id: UUID | Unset = UNSET,
) -> PreviewBrowserFixComparison | Problem | None:
    """Compare a failed required browser check with a fix run.

     Select the first later run for a fix commit or reopen an exact run.
    Returns a pending result while waiting and pins both checks and their
    workload deployments once a candidate is available.

    Args:
        slug (str):
        id (UUID):
        fix_commit_sha (str | Unset):
        fix_browser_check_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewBrowserFixComparison | Problem
    """

    return sync_detailed(
        slug=slug,
        id=id,
        client=client,
        fix_commit_sha=fix_commit_sha,
        fix_browser_check_id=fix_browser_check_id,
    ).parsed


async def asyncio_detailed(
    slug: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    fix_commit_sha: str | Unset = UNSET,
    fix_browser_check_id: UUID | Unset = UNSET,
) -> Response[PreviewBrowserFixComparison | Problem]:
    """Compare a failed required browser check with a fix run.

     Select the first later run for a fix commit or reopen an exact run.
    Returns a pending result while waiting and pins both checks and their
    workload deployments once a candidate is available.

    Args:
        slug (str):
        id (UUID):
        fix_commit_sha (str | Unset):
        fix_browser_check_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewBrowserFixComparison | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        id=id,
        fix_commit_sha=fix_commit_sha,
        fix_browser_check_id=fix_browser_check_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    fix_commit_sha: str | Unset = UNSET,
    fix_browser_check_id: UUID | Unset = UNSET,
) -> PreviewBrowserFixComparison | Problem | None:
    """Compare a failed required browser check with a fix run.

     Select the first later run for a fix commit or reopen an exact run.
    Returns a pending result while waiting and pins both checks and their
    workload deployments once a candidate is available.

    Args:
        slug (str):
        id (UUID):
        fix_commit_sha (str | Unset):
        fix_browser_check_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewBrowserFixComparison | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            id=id,
            client=client,
            fix_commit_sha=fix_commit_sha,
            fix_browser_check_id=fix_browser_check_id,
        )
    ).parsed
