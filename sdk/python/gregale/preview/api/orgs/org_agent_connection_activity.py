from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.agent_activity_response import AgentActivityResponse
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    id: str,
    *,
    before: str | Unset = UNSET,
    limit: int | Unset = UNSET,
    run: int | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["before"] = before

    params["limit"] = limit

    params["run"] = run

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{slug}/agent-connections/{id}/activity".format(
            slug=quote(str(slug), safe=""),
            id=quote(str(id), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> AgentActivityResponse | Problem | None:
    if response.status_code == 200:
        response_200 = AgentActivityResponse.from_dict(response.json())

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
) -> Response[AgentActivityResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    before: str | Unset = UNSET,
    limit: int | Unset = UNSET,
    run: int | Unset = UNSET,
) -> Response[AgentActivityResponse | Problem]:
    """Read the activity of an agent acting in an organization.

     The write requests an agent acting in the organization made in the
    last 7 days, newest first. Owners and admins only; an id that is not
    one of the organization's agents is 404.

    Args:
        slug (str):
        id (str):
        before (str | Unset):
        limit (int | Unset):
        run (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AgentActivityResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        id=id,
        before=before,
        limit=limit,
        run=run,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    before: str | Unset = UNSET,
    limit: int | Unset = UNSET,
    run: int | Unset = UNSET,
) -> AgentActivityResponse | Problem | None:
    """Read the activity of an agent acting in an organization.

     The write requests an agent acting in the organization made in the
    last 7 days, newest first. Owners and admins only; an id that is not
    one of the organization's agents is 404.

    Args:
        slug (str):
        id (str):
        before (str | Unset):
        limit (int | Unset):
        run (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AgentActivityResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        id=id,
        client=client,
        before=before,
        limit=limit,
        run=run,
    ).parsed


async def asyncio_detailed(
    slug: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    before: str | Unset = UNSET,
    limit: int | Unset = UNSET,
    run: int | Unset = UNSET,
) -> Response[AgentActivityResponse | Problem]:
    """Read the activity of an agent acting in an organization.

     The write requests an agent acting in the organization made in the
    last 7 days, newest first. Owners and admins only; an id that is not
    one of the organization's agents is 404.

    Args:
        slug (str):
        id (str):
        before (str | Unset):
        limit (int | Unset):
        run (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AgentActivityResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        id=id,
        before=before,
        limit=limit,
        run=run,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    before: str | Unset = UNSET,
    limit: int | Unset = UNSET,
    run: int | Unset = UNSET,
) -> AgentActivityResponse | Problem | None:
    """Read the activity of an agent acting in an organization.

     The write requests an agent acting in the organization made in the
    last 7 days, newest first. Owners and admins only; an id that is not
    one of the organization's agents is 404.

    Args:
        slug (str):
        id (str):
        before (str | Unset):
        limit (int | Unset):
        run (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AgentActivityResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            id=id,
            client=client,
            before=before,
            limit=limit,
            run=run,
        )
    ).parsed
