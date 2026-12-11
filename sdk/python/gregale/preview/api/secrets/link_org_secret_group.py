from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.create_secret_group_link_request import CreateSecretGroupLinkRequest
from ...models.problem import Problem
from ...models.secret_group_link import SecretGroupLink
from ...types import Response


def _get_kwargs(
    organization: str,
    name: str,
    *,
    body: CreateSecretGroupLinkRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/secret-groups/{name}/links".format(
            organization=quote(str(organization), safe=""),
            name=quote(str(name), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | SecretGroupLink | None:
    if response.status_code == 200:
        response_200 = SecretGroupLink.from_dict(response.json())

        return response_200

    if response.status_code == 201:
        response_201 = SecretGroupLink.from_dict(response.json())

        return response_201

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
) -> Response[Problem | SecretGroupLink]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateSecretGroupLinkRequest,
) -> Response[Problem | SecretGroupLink]:
    """Link a secret group of an organization to a project environment or an app scope.

     Every service of the project environment, or the app in the scope,
    receives the organization group's keys from its next start. Environment links rank
    below the environment's own secrets, app links above them, and any
    variable or app secret wins. A key another organization group already gives the
    same target at the same level is refused with
    secret_group_key_conflict. Linking an existing link returns it.

    Args:
        organization (str):
        name (str):
        body (CreateSecretGroupLinkRequest): Either project and environment, or app with an
            optional scope (default "default").

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretGroupLink]
    """

    kwargs = _get_kwargs(
        organization=organization,
        name=name,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateSecretGroupLinkRequest,
) -> Problem | SecretGroupLink | None:
    """Link a secret group of an organization to a project environment or an app scope.

     Every service of the project environment, or the app in the scope,
    receives the organization group's keys from its next start. Environment links rank
    below the environment's own secrets, app links above them, and any
    variable or app secret wins. A key another organization group already gives the
    same target at the same level is refused with
    secret_group_key_conflict. Linking an existing link returns it.

    Args:
        organization (str):
        name (str):
        body (CreateSecretGroupLinkRequest): Either project and environment, or app with an
            optional scope (default "default").

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretGroupLink
    """

    return sync_detailed(
        organization=organization,
        name=name,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateSecretGroupLinkRequest,
) -> Response[Problem | SecretGroupLink]:
    """Link a secret group of an organization to a project environment or an app scope.

     Every service of the project environment, or the app in the scope,
    receives the organization group's keys from its next start. Environment links rank
    below the environment's own secrets, app links above them, and any
    variable or app secret wins. A key another organization group already gives the
    same target at the same level is refused with
    secret_group_key_conflict. Linking an existing link returns it.

    Args:
        organization (str):
        name (str):
        body (CreateSecretGroupLinkRequest): Either project and environment, or app with an
            optional scope (default "default").

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretGroupLink]
    """

    kwargs = _get_kwargs(
        organization=organization,
        name=name,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateSecretGroupLinkRequest,
) -> Problem | SecretGroupLink | None:
    """Link a secret group of an organization to a project environment or an app scope.

     Every service of the project environment, or the app in the scope,
    receives the organization group's keys from its next start. Environment links rank
    below the environment's own secrets, app links above them, and any
    variable or app secret wins. A key another organization group already gives the
    same target at the same level is refused with
    secret_group_key_conflict. Linking an existing link returns it.

    Args:
        organization (str):
        name (str):
        body (CreateSecretGroupLinkRequest): Either project and environment, or app with an
            optional scope (default "default").

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretGroupLink
    """

    return (
        await asyncio_detailed(
            organization=organization,
            name=name,
            client=client,
            body=body,
        )
    ).parsed
