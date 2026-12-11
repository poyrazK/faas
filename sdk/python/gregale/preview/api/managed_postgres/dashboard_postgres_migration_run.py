from http import HTTPStatus
from typing import Any, cast
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.postgres_migration_rehearsal import PostgresMigrationRehearsal
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    run: UUID,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/dashboard/apps/{slug}/postgres/rehearsals/{run}".format(
            slug=quote(str(slug), safe=""),
            run=quote(str(run), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Any | PostgresMigrationRehearsal | Problem | None:
    if response.status_code == 200:
        response_200 = PostgresMigrationRehearsal.from_dict(response.json())

        return response_200

    if response.status_code == 302:
        response_302 = cast(Any, None)
        return response_302

    if response.status_code == 401:
        response_401 = cast(Any, None)
        return response_401

    if response.status_code == 404:
        response_404 = cast(Any, None)
        return response_404

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Any | PostgresMigrationRehearsal | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    run: UUID,
    *,
    client: AuthenticatedClient,
) -> Response[Any | PostgresMigrationRehearsal | Problem]:
    """Open PostgreSQL rehearsal evidence from GitHub

     A dashboard session with app-owner access can read the retained result for this run.

    Args:
        slug (str):
        run (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | PostgresMigrationRehearsal | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        run=run,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    run: UUID,
    *,
    client: AuthenticatedClient,
) -> Any | PostgresMigrationRehearsal | Problem | None:
    """Open PostgreSQL rehearsal evidence from GitHub

     A dashboard session with app-owner access can read the retained result for this run.

    Args:
        slug (str):
        run (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | PostgresMigrationRehearsal | Problem
    """

    return sync_detailed(
        slug=slug,
        run=run,
        client=client,
    ).parsed


async def asyncio_detailed(
    slug: str,
    run: UUID,
    *,
    client: AuthenticatedClient,
) -> Response[Any | PostgresMigrationRehearsal | Problem]:
    """Open PostgreSQL rehearsal evidence from GitHub

     A dashboard session with app-owner access can read the retained result for this run.

    Args:
        slug (str):
        run (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | PostgresMigrationRehearsal | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        run=run,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    run: UUID,
    *,
    client: AuthenticatedClient,
) -> Any | PostgresMigrationRehearsal | Problem | None:
    """Open PostgreSQL rehearsal evidence from GitHub

     A dashboard session with app-owner access can read the retained result for this run.

    Args:
        slug (str):
        run (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | PostgresMigrationRehearsal | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            run=run,
            client=client,
        )
    ).parsed
