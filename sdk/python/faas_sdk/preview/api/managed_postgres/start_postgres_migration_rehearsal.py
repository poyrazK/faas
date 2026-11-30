from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.postgres_migration_rehearsal import PostgresMigrationRehearsal
from ...models.postgres_migration_rehearsal_request import PostgresMigrationRehearsalRequest
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    *,
    body: PostgresMigrationRehearsalRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/postgres/rehearsals".format(
            slug=quote(str(slug), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PostgresMigrationRehearsal | Problem | None:
    if response.status_code == 202:
        response_202 = PostgresMigrationRehearsal.from_dict(response.json())

        return response_202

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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[PostgresMigrationRehearsal | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    *,
    client: AuthenticatedClient,
    body: PostgresMigrationRehearsalRequest,
) -> Response[PostgresMigrationRehearsal | Problem]:
    """Start a managed PostgreSQL migration rehearsal

     Enrolled personal workspaces can rehearse SQL and synthetic fixtures
    in an isolated temporary database. Requires a ready migration binding
    in the app's default environment, PostgreSQL manage permission and a
    verified email. Retry with the same attempt ID and plan to read the
    original admission.

    Args:
        slug (str):
        body (PostgresMigrationRehearsalRequest): SQL-only rehearsal plan. The request body
            accepts at most 1 MiB, with up to 32 migrations and 256 KiB of SQL across all fields.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresMigrationRehearsal | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient,
    body: PostgresMigrationRehearsalRequest,
) -> PostgresMigrationRehearsal | Problem | None:
    """Start a managed PostgreSQL migration rehearsal

     Enrolled personal workspaces can rehearse SQL and synthetic fixtures
    in an isolated temporary database. Requires a ready migration binding
    in the app's default environment, PostgreSQL manage permission and a
    verified email. Retry with the same attempt ID and plan to read the
    original admission.

    Args:
        slug (str):
        body (PostgresMigrationRehearsalRequest): SQL-only rehearsal plan. The request body
            accepts at most 1 MiB, with up to 32 migrations and 256 KiB of SQL across all fields.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresMigrationRehearsal | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient,
    body: PostgresMigrationRehearsalRequest,
) -> Response[PostgresMigrationRehearsal | Problem]:
    """Start a managed PostgreSQL migration rehearsal

     Enrolled personal workspaces can rehearse SQL and synthetic fixtures
    in an isolated temporary database. Requires a ready migration binding
    in the app's default environment, PostgreSQL manage permission and a
    verified email. Retry with the same attempt ID and plan to read the
    original admission.

    Args:
        slug (str):
        body (PostgresMigrationRehearsalRequest): SQL-only rehearsal plan. The request body
            accepts at most 1 MiB, with up to 32 migrations and 256 KiB of SQL across all fields.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresMigrationRehearsal | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient,
    body: PostgresMigrationRehearsalRequest,
) -> PostgresMigrationRehearsal | Problem | None:
    """Start a managed PostgreSQL migration rehearsal

     Enrolled personal workspaces can rehearse SQL and synthetic fixtures
    in an isolated temporary database. Requires a ready migration binding
    in the app's default environment, PostgreSQL manage permission and a
    verified email. Retry with the same attempt ID and plan to read the
    original admission.

    Args:
        slug (str):
        body (PostgresMigrationRehearsalRequest): SQL-only rehearsal plan. The request body
            accepts at most 1 MiB, with up to 32 migrations and 256 KiB of SQL across all fields.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresMigrationRehearsal | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            body=body,
        )
    ).parsed
