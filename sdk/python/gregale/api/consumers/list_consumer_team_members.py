from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.consumer_team_response import ConsumerTeamResponse
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    all_: bool | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["all"] = all_

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/consumer-team/{slug}/members".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ConsumerTeamResponse | Problem | None:
    if response.status_code == 200:
        response_200 = ConsumerTeamResponse.from_dict(response.json())

        return response_200

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ConsumerTeamResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    *,
    client: AuthenticatedClient,
    all_: bool | Unset = UNSET,
) -> Response[ConsumerTeamResponse | Problem]:
    """List your team's members and seats, with your consumer key.

     For an app's customers. A key issued before
    teams belongs to the owner. Owner and admins also get page_url, a
    one-hour signed link to the hosted team page.

    Args:
        slug (str):
        all_ (bool | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ConsumerTeamResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        all_=all_,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient,
    all_: bool | Unset = UNSET,
) -> ConsumerTeamResponse | Problem | None:
    """List your team's members and seats, with your consumer key.

     For an app's customers. A key issued before
    teams belongs to the owner. Owner and admins also get page_url, a
    one-hour signed link to the hosted team page.

    Args:
        slug (str):
        all_ (bool | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ConsumerTeamResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        all_=all_,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient,
    all_: bool | Unset = UNSET,
) -> Response[ConsumerTeamResponse | Problem]:
    """List your team's members and seats, with your consumer key.

     For an app's customers. A key issued before
    teams belongs to the owner. Owner and admins also get page_url, a
    one-hour signed link to the hosted team page.

    Args:
        slug (str):
        all_ (bool | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ConsumerTeamResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        all_=all_,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient,
    all_: bool | Unset = UNSET,
) -> ConsumerTeamResponse | Problem | None:
    """List your team's members and seats, with your consumer key.

     For an app's customers. A key issued before
    teams belongs to the owner. Owner and admins also get page_url, a
    one-hour signed link to the hosted team page.

    Args:
        slug (str):
        all_ (bool | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ConsumerTeamResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            all_=all_,
        )
    ).parsed
