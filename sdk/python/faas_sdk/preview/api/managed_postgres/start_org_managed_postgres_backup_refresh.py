from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ...client import AuthenticatedClient, Client
from ...models.managed_postgres_backup_refresh import ManagedPostgresBackupRefresh
from ...models.problem import Problem
from ...models.start_managed_postgres_backup_refresh_request import StartManagedPostgresBackupRefreshRequest
from ...types import Response


def _get_kwargs(
    organization: str,
    id: str,
    operation_id: UUID,
    *,
    body: StartManagedPostgresBackupRefreshRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/postgres/databases/{id}/backup-refreshes/{operation_id}".format(
            organization=quote(str(organization), safe=""),
            id=quote(str(id), safe=""),
            operation_id=quote(str(operation_id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ManagedPostgresBackupRefresh | Problem:
    if response.status_code == 202:
        response_202 = ManagedPostgresBackupRefresh.from_dict(response.json())

        return response_202

    if response.status_code == 428:
        response_428 = Problem.from_dict(response.json())

        return response_428

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ManagedPostgresBackupRefresh | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    id: str,
    operation_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: StartManagedPostgresBackupRefreshRequest,
) -> Response[ManagedPostgresBackupRefresh | Problem]:
    """Deliver and verify one fresh PostgreSQL backup (organization scope).

     Pins the approved schedule and bucket and preserves the next daily run. Agent requests require human
    approval. Reuse the exact operation UUID and plan digest after an uncertain response. Finished
    operations are retained for 30 days (organization backup refreshes submit).

    Args:
        organization (str):
        id (str):
        operation_id (UUID):
        body (StartManagedPostgresBackupRefreshRequest): The reviewed digest that authorizes a
            specific on-demand backup.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresBackupRefresh | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
        operation_id=operation_id,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    id: str,
    operation_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: StartManagedPostgresBackupRefreshRequest,
) -> ManagedPostgresBackupRefresh | Problem | None:
    """Deliver and verify one fresh PostgreSQL backup (organization scope).

     Pins the approved schedule and bucket and preserves the next daily run. Agent requests require human
    approval. Reuse the exact operation UUID and plan digest after an uncertain response. Finished
    operations are retained for 30 days (organization backup refreshes submit).

    Args:
        organization (str):
        id (str):
        operation_id (UUID):
        body (StartManagedPostgresBackupRefreshRequest): The reviewed digest that authorizes a
            specific on-demand backup.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresBackupRefresh | Problem
    """

    return sync_detailed(
        organization=organization,
        id=id,
        operation_id=operation_id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    id: str,
    operation_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: StartManagedPostgresBackupRefreshRequest,
) -> Response[ManagedPostgresBackupRefresh | Problem]:
    """Deliver and verify one fresh PostgreSQL backup (organization scope).

     Pins the approved schedule and bucket and preserves the next daily run. Agent requests require human
    approval. Reuse the exact operation UUID and plan digest after an uncertain response. Finished
    operations are retained for 30 days (organization backup refreshes submit).

    Args:
        organization (str):
        id (str):
        operation_id (UUID):
        body (StartManagedPostgresBackupRefreshRequest): The reviewed digest that authorizes a
            specific on-demand backup.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresBackupRefresh | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
        operation_id=operation_id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    id: str,
    operation_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: StartManagedPostgresBackupRefreshRequest,
) -> ManagedPostgresBackupRefresh | Problem | None:
    """Deliver and verify one fresh PostgreSQL backup (organization scope).

     Pins the approved schedule and bucket and preserves the next daily run. Agent requests require human
    approval. Reuse the exact operation UUID and plan digest after an uncertain response. Finished
    operations are retained for 30 days (organization backup refreshes submit).

    Args:
        organization (str):
        id (str):
        operation_id (UUID):
        body (StartManagedPostgresBackupRefreshRequest): The reviewed digest that authorizes a
            specific on-demand backup.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresBackupRefresh | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            id=id,
            operation_id=operation_id,
            client=client,
            body=body,
        )
    ).parsed
