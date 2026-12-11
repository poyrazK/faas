from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.managed_postgres_query_response import ManagedPostgresQueryResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    id: str,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/postgres/databases/{id}/schema".format(
            id=quote(str(id), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ManagedPostgresQueryResponse | Problem:
    if response.status_code == 200:
        response_200 = ManagedPostgresQueryResponse.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ManagedPostgresQueryResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[ManagedPostgresQueryResponse | Problem]:
    """Read a bounded snapshot of public PostgreSQL schema metadata.

     Requires data:read (or admin) and MFA. Runs one fixed read-only
    catalog statement that returns relations, columns, primary keys,
    and indexes in the public schema. Reading may wake a suspended
    database and create or refresh its read-only query identity.
    Clients must treat truncated results as incomplete. The
    kind, relation, name, and definition columns identify each object.
    A schema row may appear in any position and confirms public exists.
    Cache-Control no-store.

    Args:
        id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresQueryResponse | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: str,
    *,
    client: AuthenticatedClient | Client,
) -> ManagedPostgresQueryResponse | Problem | None:
    """Read a bounded snapshot of public PostgreSQL schema metadata.

     Requires data:read (or admin) and MFA. Runs one fixed read-only
    catalog statement that returns relations, columns, primary keys,
    and indexes in the public schema. Reading may wake a suspended
    database and create or refresh its read-only query identity.
    Clients must treat truncated results as incomplete. The
    kind, relation, name, and definition columns identify each object.
    A schema row may appear in any position and confirms public exists.
    Cache-Control no-store.

    Args:
        id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresQueryResponse | Problem
    """

    return sync_detailed(
        id=id,
        client=client,
    ).parsed


async def asyncio_detailed(
    id: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[ManagedPostgresQueryResponse | Problem]:
    """Read a bounded snapshot of public PostgreSQL schema metadata.

     Requires data:read (or admin) and MFA. Runs one fixed read-only
    catalog statement that returns relations, columns, primary keys,
    and indexes in the public schema. Reading may wake a suspended
    database and create or refresh its read-only query identity.
    Clients must treat truncated results as incomplete. The
    kind, relation, name, and definition columns identify each object.
    A schema row may appear in any position and confirms public exists.
    Cache-Control no-store.

    Args:
        id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresQueryResponse | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: str,
    *,
    client: AuthenticatedClient | Client,
) -> ManagedPostgresQueryResponse | Problem | None:
    """Read a bounded snapshot of public PostgreSQL schema metadata.

     Requires data:read (or admin) and MFA. Runs one fixed read-only
    catalog statement that returns relations, columns, primary keys,
    and indexes in the public schema. Reading may wake a suspended
    database and create or refresh its read-only query identity.
    Clients must treat truncated results as incomplete. The
    kind, relation, name, and definition columns identify each object.
    A schema row may appear in any position and confirms public exists.
    Cache-Control no-store.

    Args:
        id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresQueryResponse | Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
        )
    ).parsed
