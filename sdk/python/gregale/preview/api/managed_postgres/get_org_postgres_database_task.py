from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ...client import AuthenticatedClient, Client
from ...models.postgres_database_task import PostgresDatabaseTask
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    organization: str,
    id: str,
    task_id: UUID,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/postgres/databases/{id}/tasks/{task_id}".format(
            organization=quote(str(organization), safe=""),
            id=quote(str(id), safe=""),
            task_id=quote(str(task_id), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PostgresDatabaseTask | Problem:
    if response.status_code == 200:
        response_200 = PostgresDatabaseTask.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[PostgresDatabaseTask | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    id: str,
    task_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[PostgresDatabaseTask | Problem]:
    """Read one database task of an organization database.

     Requires the postgres:read scope (or admin) and MFA. On the organization's database. Returns the
    task's status and outcome, never its script, rows or attach credential.

    Args:
        organization (str):
        id (str):
        task_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresDatabaseTask | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
        task_id=task_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    id: str,
    task_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> PostgresDatabaseTask | Problem | None:
    """Read one database task of an organization database.

     Requires the postgres:read scope (or admin) and MFA. On the organization's database. Returns the
    task's status and outcome, never its script, rows or attach credential.

    Args:
        organization (str):
        id (str):
        task_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresDatabaseTask | Problem
    """

    return sync_detailed(
        organization=organization,
        id=id,
        task_id=task_id,
        client=client,
    ).parsed


async def asyncio_detailed(
    organization: str,
    id: str,
    task_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[PostgresDatabaseTask | Problem]:
    """Read one database task of an organization database.

     Requires the postgres:read scope (or admin) and MFA. On the organization's database. Returns the
    task's status and outcome, never its script, rows or attach credential.

    Args:
        organization (str):
        id (str):
        task_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresDatabaseTask | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
        task_id=task_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    id: str,
    task_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> PostgresDatabaseTask | Problem | None:
    """Read one database task of an organization database.

     Requires the postgres:read scope (or admin) and MFA. On the organization's database. Returns the
    task's status and outcome, never its script, rows or attach credential.

    Args:
        organization (str):
        id (str):
        task_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresDatabaseTask | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            id=id,
            task_id=task_id,
            client=client,
        )
    ).parsed
