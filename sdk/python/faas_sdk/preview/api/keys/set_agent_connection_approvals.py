from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.agent_approval_settings_request import AgentApprovalSettingsRequest
from ...models.agent_approval_settings_response import AgentApprovalSettingsResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    id: str,
    *,
    body: AgentApprovalSettingsRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/agent-connections/{id}/approvals".format(
            id=quote(str(id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> AgentApprovalSettingsResponse | Problem | None:
    if response.status_code == 200:
        response_200 = AgentApprovalSettingsResponse.from_dict(response.json())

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
) -> Response[AgentApprovalSettingsResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: AgentApprovalSettingsRequest,
) -> Response[AgentApprovalSettingsResponse | Problem]:
    """Choose what a connected agent asks a person to approve.

     Sets the connection's own approval categories, overriding the
    account's default. Needs an admin credential; an agent cannot change
    its own. An organization's floor and the agent's budget still apply.

    Args:
        id (str):
        body (AgentApprovalSettingsRequest): Kinds of action a person must approve: category
            names, or ["all"] or ["none"] alone.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AgentApprovalSettingsResponse | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: AgentApprovalSettingsRequest,
) -> AgentApprovalSettingsResponse | Problem | None:
    """Choose what a connected agent asks a person to approve.

     Sets the connection's own approval categories, overriding the
    account's default. Needs an admin credential; an agent cannot change
    its own. An organization's floor and the agent's budget still apply.

    Args:
        id (str):
        body (AgentApprovalSettingsRequest): Kinds of action a person must approve: category
            names, or ["all"] or ["none"] alone.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AgentApprovalSettingsResponse | Problem
    """

    return sync_detailed(
        id=id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: AgentApprovalSettingsRequest,
) -> Response[AgentApprovalSettingsResponse | Problem]:
    """Choose what a connected agent asks a person to approve.

     Sets the connection's own approval categories, overriding the
    account's default. Needs an admin credential; an agent cannot change
    its own. An organization's floor and the agent's budget still apply.

    Args:
        id (str):
        body (AgentApprovalSettingsRequest): Kinds of action a person must approve: category
            names, or ["all"] or ["none"] alone.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AgentApprovalSettingsResponse | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: AgentApprovalSettingsRequest,
) -> AgentApprovalSettingsResponse | Problem | None:
    """Choose what a connected agent asks a person to approve.

     Sets the connection's own approval categories, overriding the
    account's default. Needs an admin credential; an agent cannot change
    its own. An organization's floor and the agent's budget still apply.

    Args:
        id (str):
        body (AgentApprovalSettingsRequest): Kinds of action a person must approve: category
            names, or ["all"] or ["none"] alone.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AgentApprovalSettingsResponse | Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
            body=body,
        )
    ).parsed
