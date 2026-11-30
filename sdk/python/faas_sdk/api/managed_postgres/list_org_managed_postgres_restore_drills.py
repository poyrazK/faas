from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ...client import AuthenticatedClient, Client
from ...models.managed_postgres_restore_drill_list import ManagedPostgresRestoreDrillList
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    id: str,
    *,
    limit: int | Unset = 20,
    cursor: UUID | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["limit"] = limit

    json_cursor: str | Unset = UNSET
    if not isinstance(cursor, Unset):
        json_cursor = str(cursor)
    params["cursor"] = json_cursor

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs".format(
            organization=quote(str(organization), safe=""),
            id=quote(str(id), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ManagedPostgresRestoreDrillList | Problem:
    if response.status_code == 200:
        response_200 = ManagedPostgresRestoreDrillList.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ManagedPostgresRestoreDrillList | Problem]:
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
    limit: int | Unset = 20,
    cursor: UUID | Unset = UNSET,
) -> Response[ManagedPostgresRestoreDrillList | Problem]:
    """List restore drill attempts for an organization database

     Lists retained drill attempts within the organization, newest recorded first. The read includes
    previous source data identities and requires managed PostgreSQL read permission.

    Args:
        organization (str):
        id (str):
        limit (int | Unset):  Default: 20.
        cursor (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresRestoreDrillList | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
        limit=limit,
        cursor=cursor,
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
    limit: int | Unset = 20,
    cursor: UUID | Unset = UNSET,
) -> ManagedPostgresRestoreDrillList | Problem | None:
    """List restore drill attempts for an organization database

     Lists retained drill attempts within the organization, newest recorded first. The read includes
    previous source data identities and requires managed PostgreSQL read permission.

    Args:
        organization (str):
        id (str):
        limit (int | Unset):  Default: 20.
        cursor (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresRestoreDrillList | Problem
    """

    return sync_detailed(
        organization=organization,
        id=id,
        client=client,
        limit=limit,
        cursor=cursor,
    ).parsed


async def asyncio_detailed(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    limit: int | Unset = 20,
    cursor: UUID | Unset = UNSET,
) -> Response[ManagedPostgresRestoreDrillList | Problem]:
    """List restore drill attempts for an organization database

     Lists retained drill attempts within the organization, newest recorded first. The read includes
    previous source data identities and requires managed PostgreSQL read permission.

    Args:
        organization (str):
        id (str):
        limit (int | Unset):  Default: 20.
        cursor (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresRestoreDrillList | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
        limit=limit,
        cursor=cursor,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    limit: int | Unset = 20,
    cursor: UUID | Unset = UNSET,
) -> ManagedPostgresRestoreDrillList | Problem | None:
    """List restore drill attempts for an organization database

     Lists retained drill attempts within the organization, newest recorded first. The read includes
    previous source data identities and requires managed PostgreSQL read permission.

    Args:
        organization (str):
        id (str):
        limit (int | Unset):  Default: 20.
        cursor (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresRestoreDrillList | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            id=id,
            client=client,
            limit=limit,
            cursor=cursor,
        )
    ).parsed
