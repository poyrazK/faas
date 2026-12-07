from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.managed_postgres_backup_check import ManagedPostgresBackupCheck
from ...models.problem import Problem
from ...types import UNSET, Response


def _get_kwargs(
    organization: str,
    id: str,
    *,
    max_age: str,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["max_age"] = max_age

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/postgres/databases/{id}/backup-verifications/check".format(
            organization=quote(str(organization), safe=""),
            id=quote(str(id), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ManagedPostgresBackupCheck | Problem:
    if response.status_code == 200:
        response_200 = ManagedPostgresBackupCheck.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ManagedPostgresBackupCheck | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    max_age: str,
) -> Response[ManagedPostgresBackupCheck | Problem]:
    """Check portable PostgreSQL backup freshness (organization scope).

     Evaluates a passing receipt for the latest delivery and measures age from the original archive
    capture. Uses recorded metadata and the server clock. Requires PostgreSQL read permission
    (organization backup verifications check read).

    Args:
        organization (str):
        id (str):
        max_age (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresBackupCheck | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
        max_age=max_age,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    max_age: str,
) -> ManagedPostgresBackupCheck | Problem | None:
    """Check portable PostgreSQL backup freshness (organization scope).

     Evaluates a passing receipt for the latest delivery and measures age from the original archive
    capture. Uses recorded metadata and the server clock. Requires PostgreSQL read permission
    (organization backup verifications check read).

    Args:
        organization (str):
        id (str):
        max_age (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresBackupCheck | Problem
    """

    return sync_detailed(
        organization=organization,
        id=id,
        client=client,
        max_age=max_age,
    ).parsed


async def asyncio_detailed(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    max_age: str,
) -> Response[ManagedPostgresBackupCheck | Problem]:
    """Check portable PostgreSQL backup freshness (organization scope).

     Evaluates a passing receipt for the latest delivery and measures age from the original archive
    capture. Uses recorded metadata and the server clock. Requires PostgreSQL read permission
    (organization backup verifications check read).

    Args:
        organization (str):
        id (str):
        max_age (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresBackupCheck | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
        max_age=max_age,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    max_age: str,
) -> ManagedPostgresBackupCheck | Problem | None:
    """Check portable PostgreSQL backup freshness (organization scope).

     Evaluates a passing receipt for the latest delivery and measures age from the original archive
    capture. Uses recorded metadata and the server clock. Requires PostgreSQL read permission
    (organization backup verifications check read).

    Args:
        organization (str):
        id (str):
        max_age (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresBackupCheck | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            id=id,
            client=client,
            max_age=max_age,
        )
    ).parsed
