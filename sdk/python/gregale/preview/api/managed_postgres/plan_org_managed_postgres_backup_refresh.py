from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.managed_postgres_backup_refresh_plan import ManagedPostgresBackupRefreshPlan
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    organization: str,
    id: str,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/postgres/databases/{id}/backup-refreshes/plan".format(
            organization=quote(str(organization), safe=""),
            id=quote(str(id), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ManagedPostgresBackupRefreshPlan | Problem:
    if response.status_code == 200:
        response_200 = ManagedPostgresBackupRefreshPlan.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ManagedPostgresBackupRefreshPlan | Problem]:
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
) -> Response[ManagedPostgresBackupRefreshPlan | Problem]:
    """Review a fresh PostgreSQL backup delivery and verification (organization scope).

     Reads the current daily schedule and exact private bucket. The proposed operation exports an
    archive, delivers it to that bucket, restores it into a temporary database, checks SQL and confirms
    cleanup. Storage and verification usage applies (organization backup refreshes plan read).

    Args:
        organization (str):
        id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresBackupRefreshPlan | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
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
) -> ManagedPostgresBackupRefreshPlan | Problem | None:
    """Review a fresh PostgreSQL backup delivery and verification (organization scope).

     Reads the current daily schedule and exact private bucket. The proposed operation exports an
    archive, delivers it to that bucket, restores it into a temporary database, checks SQL and confirms
    cleanup. Storage and verification usage applies (organization backup refreshes plan read).

    Args:
        organization (str):
        id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresBackupRefreshPlan | Problem
    """

    return sync_detailed(
        organization=organization,
        id=id,
        client=client,
    ).parsed


async def asyncio_detailed(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[ManagedPostgresBackupRefreshPlan | Problem]:
    """Review a fresh PostgreSQL backup delivery and verification (organization scope).

     Reads the current daily schedule and exact private bucket. The proposed operation exports an
    archive, delivers it to that bucket, restores it into a temporary database, checks SQL and confirms
    cleanup. Storage and verification usage applies (organization backup refreshes plan read).

    Args:
        organization (str):
        id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresBackupRefreshPlan | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
) -> ManagedPostgresBackupRefreshPlan | Problem | None:
    """Review a fresh PostgreSQL backup delivery and verification (organization scope).

     Reads the current daily schedule and exact private bucket. The proposed operation exports an
    archive, delivers it to that bucket, restores it into a temporary database, checks SQL and confirms
    cleanup. Storage and verification usage applies (organization backup refreshes plan read).

    Args:
        organization (str):
        id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresBackupRefreshPlan | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            id=id,
            client=client,
        )
    ).parsed
