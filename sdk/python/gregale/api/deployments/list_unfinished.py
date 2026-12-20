from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.unfinished_work import UnfinishedWork
from ...types import Response


def _get_kwargs() -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/unfinished",
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | UnfinishedWork | None:
    if response.status_code == 200:
        response_200 = UnfinishedWork.from_dict(response.json())

        return response_200

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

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
) -> Response[Problem | UnfinishedWork]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | UnfinishedWork]:
    """List deploy work left in progress, with the step that continues each item.

     Requires read access. Lists first Git previews (only to a caller with personal workspace deploy
    access), releases that have not gone live, and live releases staged at 0%, split or rolling out that
    were never promoted, newest first, at most 50. Each item names its next step as an action, never a
    client command. This read never wakes an app, probes a deployment or contacts GitHub.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | UnfinishedWork]
    """

    kwargs = _get_kwargs()

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
) -> Problem | UnfinishedWork | None:
    """List deploy work left in progress, with the step that continues each item.

     Requires read access. Lists first Git previews (only to a caller with personal workspace deploy
    access), releases that have not gone live, and live releases staged at 0%, split or rolling out that
    were never promoted, newest first, at most 50. Each item names its next step as an action, never a
    client command. This read never wakes an app, probes a deployment or contacts GitHub.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | UnfinishedWork
    """

    return sync_detailed(
        client=client,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | UnfinishedWork]:
    """List deploy work left in progress, with the step that continues each item.

     Requires read access. Lists first Git previews (only to a caller with personal workspace deploy
    access), releases that have not gone live, and live releases staged at 0%, split or rolling out that
    were never promoted, newest first, at most 50. Each item names its next step as an action, never a
    client command. This read never wakes an app, probes a deployment or contacts GitHub.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | UnfinishedWork]
    """

    kwargs = _get_kwargs()

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
) -> Problem | UnfinishedWork | None:
    """List deploy work left in progress, with the step that continues each item.

     Requires read access. Lists first Git previews (only to a caller with personal workspace deploy
    access), releases that have not gone live, and live releases staged at 0%, split or rolling out that
    were never promoted, newest first, at most 50. Each item names its next step as an action, never a
    client command. This read never wakes an app, probes a deployment or contacts GitHub.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | UnfinishedWork
    """

    return (
        await asyncio_detailed(
            client=client,
        )
    ).parsed
