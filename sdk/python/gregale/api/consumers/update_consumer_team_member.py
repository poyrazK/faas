from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.consumer_team_member import ConsumerTeamMember
from ...models.problem import Problem
from ...models.update_consumer_team_member_request import UpdateConsumerTeamMemberRequest
from ...types import Response


def _get_kwargs(
    slug: str,
    member_id: str,
    *,
    body: UpdateConsumerTeamMemberRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "patch",
        "url": "/v1/consumer-team/{slug}/members/{member_id}".format(
            slug=quote(str(slug), safe=""),
            member_id=quote(str(member_id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ConsumerTeamMember | Problem | None:
    if response.status_code == 200:
        response_200 = ConsumerTeamMember.from_dict(response.json())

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

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ConsumerTeamMember | Problem]:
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
    body: UpdateConsumerTeamMemberRequest,
) -> Response[ConsumerTeamMember | Problem]:
    """Change a member's role or monthly unit cap, with your consumer key.

     Owner and admins only. The owner changes only by transfer.

    Args:
        slug (str):
        member_id (str):
        body (UpdateConsumerTeamMemberRequest): Changes a member below owner; omitted fields stay.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ConsumerTeamMember | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        member_id=member_id,
        body=body,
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
    body: UpdateConsumerTeamMemberRequest,
) -> ConsumerTeamMember | Problem | None:
    """Change a member's role or monthly unit cap, with your consumer key.

     Owner and admins only. The owner changes only by transfer.

    Args:
        slug (str):
        member_id (str):
        body (UpdateConsumerTeamMemberRequest): Changes a member below owner; omitted fields stay.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ConsumerTeamMember | Problem
    """

    return sync_detailed(
        slug=slug,
        member_id=member_id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    member_id: str,
    *,
    client: AuthenticatedClient,
    body: UpdateConsumerTeamMemberRequest,
) -> Response[ConsumerTeamMember | Problem]:
    """Change a member's role or monthly unit cap, with your consumer key.

     Owner and admins only. The owner changes only by transfer.

    Args:
        slug (str):
        member_id (str):
        body (UpdateConsumerTeamMemberRequest): Changes a member below owner; omitted fields stay.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ConsumerTeamMember | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        member_id=member_id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    member_id: str,
    *,
    client: AuthenticatedClient,
    body: UpdateConsumerTeamMemberRequest,
) -> ConsumerTeamMember | Problem | None:
    """Change a member's role or monthly unit cap, with your consumer key.

     Owner and admins only. The owner changes only by transfer.

    Args:
        slug (str):
        member_id (str):
        body (UpdateConsumerTeamMemberRequest): Changes a member below owner; omitted fields stay.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ConsumerTeamMember | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            member_id=member_id,
            client=client,
            body=body,
        )
    ).parsed
