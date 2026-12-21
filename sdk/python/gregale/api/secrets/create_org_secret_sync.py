from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.create_secret_sync_request import CreateSecretSyncRequest
from ...models.problem import Problem
from ...models.secret_sync_response import SecretSyncResponse
from ...types import Response


def _get_kwargs(
    organization: str,
    *,
    body: CreateSecretSyncRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/secret-syncs".format(
            organization=quote(str(organization), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | SecretSyncResponse | None:
    if response.status_code == 200:
        response_200 = SecretSyncResponse.from_dict(response.json())

        return response_200

    if response.status_code == 201:
        response_201 = SecretSyncResponse.from_dict(response.json())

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

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | SecretSyncResponse]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateSecretSyncRequest,
) -> Response[Problem | SecretSyncResponse]:
    """Sync an app's secrets from a Doppler config (organization).

     Checks the token with one read, saves the sync and applies its first
    run. With dry_run the plan is returned and nothing is saved. An
    existing key is skipped and named unless adopt is set.
    On the organization's routes the sync belongs to the organization, and its members with access to
    the app can use it.

    Args:
        organization (str):
        body (CreateSecretSyncRequest): Creates a sync from a provider source into an app scope, a
            project environment or a secret group.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretSyncResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateSecretSyncRequest,
) -> Problem | SecretSyncResponse | None:
    """Sync an app's secrets from a Doppler config (organization).

     Checks the token with one read, saves the sync and applies its first
    run. With dry_run the plan is returned and nothing is saved. An
    existing key is skipped and named unless adopt is set.
    On the organization's routes the sync belongs to the organization, and its members with access to
    the app can use it.

    Args:
        organization (str):
        body (CreateSecretSyncRequest): Creates a sync from a provider source into an app scope, a
            project environment or a secret group.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretSyncResponse
    """

    return sync_detailed(
        organization=organization,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateSecretSyncRequest,
) -> Response[Problem | SecretSyncResponse]:
    """Sync an app's secrets from a Doppler config (organization).

     Checks the token with one read, saves the sync and applies its first
    run. With dry_run the plan is returned and nothing is saved. An
    existing key is skipped and named unless adopt is set.
    On the organization's routes the sync belongs to the organization, and its members with access to
    the app can use it.

    Args:
        organization (str):
        body (CreateSecretSyncRequest): Creates a sync from a provider source into an app scope, a
            project environment or a secret group.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretSyncResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateSecretSyncRequest,
) -> Problem | SecretSyncResponse | None:
    """Sync an app's secrets from a Doppler config (organization).

     Checks the token with one read, saves the sync and applies its first
    run. With dry_run the plan is returned and nothing is saved. An
    existing key is skipped and named unless adopt is set.
    On the organization's routes the sync belongs to the organization, and its members with access to
    the app can use it.

    Args:
        organization (str):
        body (CreateSecretSyncRequest): Creates a sync from a provider source into an app scope, a
            project environment or a secret group.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretSyncResponse
    """

    return (
        await asyncio_detailed(
            organization=organization,
            client=client,
            body=body,
        )
    ).parsed
