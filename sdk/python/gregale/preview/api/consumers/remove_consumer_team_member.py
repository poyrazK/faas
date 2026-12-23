from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.remove_consumer_team_member_response import RemoveConsumerTeamMemberResponse
from ...types import Response


def _get_kwargs(
    slug: str,
    member_id: str,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "delete",
        "url": "/v1/consumer-team/{slug}/members/{member_id}".format(
            slug=quote(str(slug), safe=""),
            member_id=quote(str(member_id), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | RemoveConsumerTeamMemberResponse | None:
    if response.status_code == 200:
        response_200 = RemoveConsumerTeamMemberResponse.from_dict(response.json())

        return response_200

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
) -> Response[Problem | RemoveConsumerTeamMemberResponse]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    member_id: str,
    *,
    client: AuthenticatedClient,
) -> Response[Problem | RemoveConsumerTeamMemberResponse]:
    """Remove a member or cancel an invite, with your consumer key.

     Owner and admins remove anyone but the owner; a member may remove
    themselves. The member's keys are revoked in the same step.

    Args:
        slug (str):
        member_id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RemoveConsumerTeamMemberResponse]
    """

    kwargs = _get_kwargs(
        slug=slug,
        member_id=member_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    member_id: str,
    *,
    client: AuthenticatedClient,
) -> Problem | RemoveConsumerTeamMemberResponse | None:
    """Remove a member or cancel an invite, with your consumer key.

     Owner and admins remove anyone but the owner; a member may remove
    themselves. The member's keys are revoked in the same step.

    Args:
        slug (str):
        member_id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RemoveConsumerTeamMemberResponse
    """

    return sync_detailed(
        slug=slug,
        member_id=member_id,
        client=client,
    ).parsed


async def asyncio_detailed(
    slug: str,
    member_id: str,
    *,
    client: AuthenticatedClient,
) -> Response[Problem | RemoveConsumerTeamMemberResponse]:
    """Remove a member or cancel an invite, with your consumer key.

     Owner and admins remove anyone but the owner; a member may remove
    themselves. The member's keys are revoked in the same step.

    Args:
        slug (str):
        member_id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RemoveConsumerTeamMemberResponse]
    """

    kwargs = _get_kwargs(
        slug=slug,
        member_id=member_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    member_id: str,
    *,
    client: AuthenticatedClient,
) -> Problem | RemoveConsumerTeamMemberResponse | None:
    """Remove a member or cancel an invite, with your consumer key.

     Owner and admins remove anyone but the owner; a member may remove
    themselves. The member's keys are revoked in the same step.

    Args:
        slug (str):
        member_id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RemoveConsumerTeamMemberResponse
    """

    return (
        await asyncio_detailed(
            slug=slug,
            member_id=member_id,
            client=client,
        )
    ).parsed
