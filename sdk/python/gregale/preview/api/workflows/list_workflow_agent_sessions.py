from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.list_workflow_agent_sessions_response_200 import ListWorkflowAgentSessionsResponse200
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    name: str,
    *,
    q: str | Unset = UNSET,
    after: UUID | Unset = UNSET,
    limit: int | Unset = 20,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["q"] = q

    json_after: str | Unset = UNSET
    if not isinstance(after, Unset):
        json_after = str(after)
    params["after"] = json_after

    params["limit"] = limit

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/workflows/{name}/agent-sessions".format(
            slug=quote(str(slug), safe=""),
            name=quote(str(name), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ListWorkflowAgentSessionsResponse200 | Problem | None:
    if response.status_code == 200:
        response_200 = ListWorkflowAgentSessionsResponse200.from_dict(response.json())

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

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ListWorkflowAgentSessionsResponse200 | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    q: str | Unset = UNSET,
    after: UUID | Unset = UNSET,
    limit: int | Unset = 20,
) -> Response[ListWorkflowAgentSessionsResponse200 | Problem]:
    """Search session history by user message or session ID, newest first.

    Args:
        slug (str):
        name (str):
        q (str | Unset):
        after (UUID | Unset):
        limit (int | Unset):  Default: 20.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ListWorkflowAgentSessionsResponse200 | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        name=name,
        q=q,
        after=after,
        limit=limit,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    q: str | Unset = UNSET,
    after: UUID | Unset = UNSET,
    limit: int | Unset = 20,
) -> ListWorkflowAgentSessionsResponse200 | Problem | None:
    """Search session history by user message or session ID, newest first.

    Args:
        slug (str):
        name (str):
        q (str | Unset):
        after (UUID | Unset):
        limit (int | Unset):  Default: 20.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ListWorkflowAgentSessionsResponse200 | Problem
    """

    return sync_detailed(
        slug=slug,
        name=name,
        client=client,
        q=q,
        after=after,
        limit=limit,
    ).parsed


async def asyncio_detailed(
    slug: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    q: str | Unset = UNSET,
    after: UUID | Unset = UNSET,
    limit: int | Unset = 20,
) -> Response[ListWorkflowAgentSessionsResponse200 | Problem]:
    """Search session history by user message or session ID, newest first.

    Args:
        slug (str):
        name (str):
        q (str | Unset):
        after (UUID | Unset):
        limit (int | Unset):  Default: 20.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ListWorkflowAgentSessionsResponse200 | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        name=name,
        q=q,
        after=after,
        limit=limit,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    q: str | Unset = UNSET,
    after: UUID | Unset = UNSET,
    limit: int | Unset = 20,
) -> ListWorkflowAgentSessionsResponse200 | Problem | None:
    """Search session history by user message or session ID, newest first.

    Args:
        slug (str):
        name (str):
        q (str | Unset):
        after (UUID | Unset):
        limit (int | Unset):  Default: 20.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ListWorkflowAgentSessionsResponse200 | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            name=name,
            client=client,
            q=q,
            after=after,
            limit=limit,
        )
    ).parsed
