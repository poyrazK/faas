from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.managed_postgres_backup_verification import ManagedPostgresBackupVerification
from ...models.managed_postgres_backup_verification_request import ManagedPostgresBackupVerificationRequest
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    organization: str,
    id: str,
    *,
    body: ManagedPostgresBackupVerificationRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/postgres/databases/{id}/backup-verifications".format(
            organization=quote(str(organization), safe=""),
            id=quote(str(id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ManagedPostgresBackupVerification | Problem:
    if response.status_code == 200:
        response_200 = ManagedPostgresBackupVerification.from_dict(response.json())

        return response_200

    if response.status_code == 202:
        response_202 = ManagedPostgresBackupVerification.from_dict(response.json())

        return response_202

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ManagedPostgresBackupVerification | Problem]:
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
    body: ManagedPostgresBackupVerificationRequest,
) -> Response[ManagedPostgresBackupVerification | Problem]:
    """Verify the latest delivered portable PostgreSQL backup (organization scope).

     Pin the latest delivery from the current schedule. The worker checks the stored archive, restores it
    into a temporary database, runs read-only SQL, and confirms cleanup. Requires PostgreSQL management
    permission. Reuse the request ID to recover the same receipt for 30 days (organization backup
    verifications submit).

    Args:
        organization (str):
        id (str):
        body (ManagedPostgresBackupVerificationRequest): The request identifier used to start or
            resume verification of the latest delivery.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresBackupVerification | Problem]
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
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: ManagedPostgresBackupVerificationRequest,
) -> ManagedPostgresBackupVerification | Problem | None:
    """Verify the latest delivered portable PostgreSQL backup (organization scope).

     Pin the latest delivery from the current schedule. The worker checks the stored archive, restores it
    into a temporary database, runs read-only SQL, and confirms cleanup. Requires PostgreSQL management
    permission. Reuse the request ID to recover the same receipt for 30 days (organization backup
    verifications submit).

    Args:
        organization (str):
        id (str):
        body (ManagedPostgresBackupVerificationRequest): The request identifier used to start or
            resume verification of the latest delivery.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresBackupVerification | Problem
    """

    return sync_detailed(
        organization=organization,
        id=id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: ManagedPostgresBackupVerificationRequest,
) -> Response[ManagedPostgresBackupVerification | Problem]:
    """Verify the latest delivered portable PostgreSQL backup (organization scope).

     Pin the latest delivery from the current schedule. The worker checks the stored archive, restores it
    into a temporary database, runs read-only SQL, and confirms cleanup. Requires PostgreSQL management
    permission. Reuse the request ID to recover the same receipt for 30 days (organization backup
    verifications submit).

    Args:
        organization (str):
        id (str):
        body (ManagedPostgresBackupVerificationRequest): The request identifier used to start or
            resume verification of the latest delivery.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresBackupVerification | Problem]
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
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: ManagedPostgresBackupVerificationRequest,
) -> ManagedPostgresBackupVerification | Problem | None:
    """Verify the latest delivered portable PostgreSQL backup (organization scope).

     Pin the latest delivery from the current schedule. The worker checks the stored archive, restores it
    into a temporary database, runs read-only SQL, and confirms cleanup. Requires PostgreSQL management
    permission. Reuse the request ID to recover the same receipt for 30 days (organization backup
    verifications submit).

    Args:
        organization (str):
        id (str):
        body (ManagedPostgresBackupVerificationRequest): The request identifier used to start or
            resume verification of the latest delivery.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresBackupVerification | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            id=id,
            client=client,
            body=body,
        )
    ).parsed
