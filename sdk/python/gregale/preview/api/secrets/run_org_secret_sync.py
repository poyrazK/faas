from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.run_secret_sync_request import RunSecretSyncRequest
from ...models.secret_sync_response import SecretSyncResponse
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    id: UUID,
    *,
    body: RunSecretSyncRequest | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/secret-syncs/{id}/run".format(
            organization=quote(str(organization), safe=""),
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
) -> Problem | SecretSyncResponse | None:
    if response.status_code == 200:
        response_200 = SecretSyncResponse.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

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
) -> Response[Problem | SecretSyncResponse]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: RunSecretSyncRequest | Unset = UNSET,
) -> Response[Problem | SecretSyncResponse]:
    """Run a secret sync now (organization).

     Reads the source and applies changes now. confirm_removals applies a
    run held as paused_large_removal once.
    On the organization's routes the sync belongs to the organization, and its members with access to
    the app can use it.

    Args:
        organization (str):
        id (UUID):
        body (RunSecretSyncRequest | Unset): Options for running a sync now.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretSyncResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: RunSecretSyncRequest | Unset = UNSET,
) -> Problem | SecretSyncResponse | None:
    """Run a secret sync now (organization).

     Reads the source and applies changes now. confirm_removals applies a
    run held as paused_large_removal once.
    On the organization's routes the sync belongs to the organization, and its members with access to
    the app can use it.

    Args:
        organization (str):
        id (UUID):
        body (RunSecretSyncRequest | Unset): Options for running a sync now.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretSyncResponse
    """

    return sync_detailed(
        organization=organization,
        id=id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: RunSecretSyncRequest | Unset = UNSET,
) -> Response[Problem | SecretSyncResponse]:
    """Run a secret sync now (organization).

     Reads the source and applies changes now. confirm_removals applies a
    run held as paused_large_removal once.
    On the organization's routes the sync belongs to the organization, and its members with access to
    the app can use it.

    Args:
        organization (str):
        id (UUID):
        body (RunSecretSyncRequest | Unset): Options for running a sync now.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretSyncResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: RunSecretSyncRequest | Unset = UNSET,
) -> Problem | SecretSyncResponse | None:
    """Run a secret sync now (organization).

     Reads the source and applies changes now. confirm_removals applies a
    run held as paused_large_removal once.
    On the organization's routes the sync belongs to the organization, and its members with access to
    the app can use it.

    Args:
        organization (str):
        id (UUID):
        body (RunSecretSyncRequest | Unset): Options for running a sync now.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretSyncResponse
    """

    return (
        await asyncio_detailed(
            organization=organization,
            id=id,
            client=client,
            body=body,
        )
    ).parsed
