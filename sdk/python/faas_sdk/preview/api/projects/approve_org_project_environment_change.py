from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.decide_environment_change_request import DecideEnvironmentChangeRequest
from ...models.decide_environment_change_response import DecideEnvironmentChangeResponse
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    id: UUID,
    *,
    body: DecideEnvironmentChangeRequest | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/changes/{id}/approve".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            id=quote(str(id), safe=""),
        ),
    }

    if not isinstance(body, Unset):
        _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> DecideEnvironmentChangeResponse | Problem | None:
    if response.status_code == 200:
        response_200 = DecideEnvironmentChangeResponse.from_dict(response.json())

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

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[DecideEnvironmentChangeResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    slug: str,
    environment: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: DecideEnvironmentChangeRequest | Unset = UNSET,
) -> Response[DecideEnvironmentChangeResponse | Problem]:
    """Approve a change held in a company project.

     An owner or admin of a company project approves in person (a session or their own CLI login);
    organization API keys cannot decide, and nobody decides their own change. Approving a held deploy
    unlocks its staged release; start it with POST /v1/deployments/{id}/promote, which applies every
    check a staged release meets when it starts.

    Args:
        organization (str):
        slug (str):
        environment (str):
        id (UUID):
        body (DecideEnvironmentChangeRequest | Unset): An owner's or admin's decision on a held
            change.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DecideEnvironmentChangeResponse | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        id=id,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    environment: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: DecideEnvironmentChangeRequest | Unset = UNSET,
) -> DecideEnvironmentChangeResponse | Problem | None:
    """Approve a change held in a company project.

     An owner or admin of a company project approves in person (a session or their own CLI login);
    organization API keys cannot decide, and nobody decides their own change. Approving a held deploy
    unlocks its staged release; start it with POST /v1/deployments/{id}/promote, which applies every
    check a staged release meets when it starts.

    Args:
        organization (str):
        slug (str):
        environment (str):
        id (UUID):
        body (DecideEnvironmentChangeRequest | Unset): An owner's or admin's decision on a held
            change.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DecideEnvironmentChangeResponse | Problem
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        id=id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: DecideEnvironmentChangeRequest | Unset = UNSET,
) -> Response[DecideEnvironmentChangeResponse | Problem]:
    """Approve a change held in a company project.

     An owner or admin of a company project approves in person (a session or their own CLI login);
    organization API keys cannot decide, and nobody decides their own change. Approving a held deploy
    unlocks its staged release; start it with POST /v1/deployments/{id}/promote, which applies every
    check a staged release meets when it starts.

    Args:
        organization (str):
        slug (str):
        environment (str):
        id (UUID):
        body (DecideEnvironmentChangeRequest | Unset): An owner's or admin's decision on a held
            change.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DecideEnvironmentChangeResponse | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        id=id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: DecideEnvironmentChangeRequest | Unset = UNSET,
) -> DecideEnvironmentChangeResponse | Problem | None:
    """Approve a change held in a company project.

     An owner or admin of a company project approves in person (a session or their own CLI login);
    organization API keys cannot decide, and nobody decides their own change. Approving a held deploy
    unlocks its staged release; start it with POST /v1/deployments/{id}/promote, which applies every
    check a staged release meets when it starts.

    Args:
        organization (str):
        slug (str):
        environment (str):
        id (UUID):
        body (DecideEnvironmentChangeRequest | Unset): An owner's or admin's decision on a held
            change.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DecideEnvironmentChangeResponse | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            id=id,
            client=client,
            body=body,
        )
    ).parsed
