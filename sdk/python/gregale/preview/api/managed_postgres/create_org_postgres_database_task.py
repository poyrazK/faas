from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.create_postgres_database_task_request import CreatePostgresDatabaseTaskRequest
from ...models.postgres_database_task import PostgresDatabaseTask
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    organization: str,
    id: str,
    *,
    body: CreatePostgresDatabaseTaskRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/postgres/databases/{id}/tasks".format(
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
) -> PostgresDatabaseTask | Problem:
    if response.status_code == 201:
        response_201 = PostgresDatabaseTask.from_dict(response.json())

        return response_201

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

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
    *,
    client: AuthenticatedClient | Client,
    body: CreatePostgresDatabaseTaskRequest,
) -> Response[PostgresDatabaseTask | Problem]:
    """Run SQL on an organization database no app is bound to, as a database task.

     Requires the data:read scope (or admin) and MFA; write mode also
    requires postgres:manage. On the organization's database. Admits a database task: the script runs
    in a task VM that belongs to
    the database, as a per-task platform login, and its results stream
    back over the attach session. The request names only the script's
    SHA-256 and size; the script itself travels over the session.
    Refused with postgres_database_bound once any app is bound to the
    database, with postgres_database_not_ready unless the database is
    ready, with postgres_database_task_active while another task of
    it is in progress, and with postgres_database_task_unsupported (501)
    when the database's backend cannot issue the task's login. Each task
    issues that login again with a new password, turned off when the task
    ends. Write mode also requires a verified email. The audit log records the script's SHA-256
    and size, never its text. Cache-Control no-store: the attach token
    is shown once.

    Args:
        organization (str):
        id (str):
        body (CreatePostgresDatabaseTaskRequest): A database task request. The script travels over
            the attach session; the request names its SHA-256 and size.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresDatabaseTask | Problem]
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
    body: CreatePostgresDatabaseTaskRequest,
) -> PostgresDatabaseTask | Problem | None:
    """Run SQL on an organization database no app is bound to, as a database task.

     Requires the data:read scope (or admin) and MFA; write mode also
    requires postgres:manage. On the organization's database. Admits a database task: the script runs
    in a task VM that belongs to
    the database, as a per-task platform login, and its results stream
    back over the attach session. The request names only the script's
    SHA-256 and size; the script itself travels over the session.
    Refused with postgres_database_bound once any app is bound to the
    database, with postgres_database_not_ready unless the database is
    ready, with postgres_database_task_active while another task of
    it is in progress, and with postgres_database_task_unsupported (501)
    when the database's backend cannot issue the task's login. Each task
    issues that login again with a new password, turned off when the task
    ends. Write mode also requires a verified email. The audit log records the script's SHA-256
    and size, never its text. Cache-Control no-store: the attach token
    is shown once.

    Args:
        organization (str):
        id (str):
        body (CreatePostgresDatabaseTaskRequest): A database task request. The script travels over
            the attach session; the request names its SHA-256 and size.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresDatabaseTask | Problem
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
    body: CreatePostgresDatabaseTaskRequest,
) -> Response[PostgresDatabaseTask | Problem]:
    """Run SQL on an organization database no app is bound to, as a database task.

     Requires the data:read scope (or admin) and MFA; write mode also
    requires postgres:manage. On the organization's database. Admits a database task: the script runs
    in a task VM that belongs to
    the database, as a per-task platform login, and its results stream
    back over the attach session. The request names only the script's
    SHA-256 and size; the script itself travels over the session.
    Refused with postgres_database_bound once any app is bound to the
    database, with postgres_database_not_ready unless the database is
    ready, with postgres_database_task_active while another task of
    it is in progress, and with postgres_database_task_unsupported (501)
    when the database's backend cannot issue the task's login. Each task
    issues that login again with a new password, turned off when the task
    ends. Write mode also requires a verified email. The audit log records the script's SHA-256
    and size, never its text. Cache-Control no-store: the attach token
    is shown once.

    Args:
        organization (str):
        id (str):
        body (CreatePostgresDatabaseTaskRequest): A database task request. The script travels over
            the attach session; the request names its SHA-256 and size.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresDatabaseTask | Problem]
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
    body: CreatePostgresDatabaseTaskRequest,
) -> PostgresDatabaseTask | Problem | None:
    """Run SQL on an organization database no app is bound to, as a database task.

     Requires the data:read scope (or admin) and MFA; write mode also
    requires postgres:manage. On the organization's database. Admits a database task: the script runs
    in a task VM that belongs to
    the database, as a per-task platform login, and its results stream
    back over the attach session. The request names only the script's
    SHA-256 and size; the script itself travels over the session.
    Refused with postgres_database_bound once any app is bound to the
    database, with postgres_database_not_ready unless the database is
    ready, with postgres_database_task_active while another task of
    it is in progress, and with postgres_database_task_unsupported (501)
    when the database's backend cannot issue the task's login. Each task
    issues that login again with a new password, turned off when the task
    ends. Write mode also requires a verified email. The audit log records the script's SHA-256
    and size, never its text. Cache-Control no-store: the attach token
    is shown once.

    Args:
        organization (str):
        id (str):
        body (CreatePostgresDatabaseTaskRequest): A database task request. The script travels over
            the attach session; the request names its SHA-256 and size.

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
            client=client,
            body=body,
        )
    ).parsed
