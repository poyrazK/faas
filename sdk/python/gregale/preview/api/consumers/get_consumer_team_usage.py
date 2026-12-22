from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.consumer_team_usage_response import ConsumerTeamUsageResponse
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    months: int | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["months"] = months

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/consumer-team/{slug}/usage".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ConsumerTeamUsageResponse | Problem | None:
    if response.status_code == 200:
        response_200 = ConsumerTeamUsageResponse.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ConsumerTeamUsageResponse | Problem]:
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
    months: int | Unset = UNSET,
) -> Response[ConsumerTeamUsageResponse | Problem]:
    """Read each member's share of the team's usage, with your consumer key.

     Sums whole UTC months, the current one included. Owner and admins
    see every member; a member sees only their own row.

    Args:
        slug (str):
        months (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ConsumerTeamUsageResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        months=months,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient,
    months: int | Unset = UNSET,
) -> ConsumerTeamUsageResponse | Problem | None:
    """Read each member's share of the team's usage, with your consumer key.

     Sums whole UTC months, the current one included. Owner and admins
    see every member; a member sees only their own row.

    Args:
        slug (str):
        months (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ConsumerTeamUsageResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        months=months,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient,
    months: int | Unset = UNSET,
) -> Response[ConsumerTeamUsageResponse | Problem]:
    """Read each member's share of the team's usage, with your consumer key.

     Sums whole UTC months, the current one included. Owner and admins
    see every member; a member sees only their own row.

    Args:
        slug (str):
        months (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ConsumerTeamUsageResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        months=months,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient,
    months: int | Unset = UNSET,
) -> ConsumerTeamUsageResponse | Problem | None:
    """Read each member's share of the team's usage, with your consumer key.

     Sums whole UTC months, the current one included. Owner and admins
    see every member; a member sees only their own row.

    Args:
        slug (str):
        months (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ConsumerTeamUsageResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            months=months,
        )
    ).parsed
