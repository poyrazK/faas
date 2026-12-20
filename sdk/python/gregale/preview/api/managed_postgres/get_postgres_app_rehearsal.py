from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.postgres_app_rehearsal import PostgresAppRehearsal
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    run: UUID,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/postgres/app-recovery-rehearsals/{run}".format(
            slug=quote(str(slug), safe=""),
            run=quote(str(run), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PostgresAppRehearsal | Problem | None:
    if response.status_code == 200:
        response_200 = PostgresAppRehearsal.from_dict(response.json())

        return response_200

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
) -> Response[PostgresAppRehearsal | Problem]:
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
) -> Response[PostgresAppRehearsal | Problem]:
    """Read the app recovery verdict and cleanup status.

     Requires deployment and PostgreSQL read scopes for the parent app.

    Args:
        slug (str):
        run (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresAppRehearsal | Problem]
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
) -> PostgresAppRehearsal | Problem | None:
    """Read the app recovery verdict and cleanup status.

     Requires deployment and PostgreSQL read scopes for the parent app.

    Args:
        slug (str):
        run (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresAppRehearsal | Problem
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
) -> Response[PostgresAppRehearsal | Problem]:
    """Read the app recovery verdict and cleanup status.

     Requires deployment and PostgreSQL read scopes for the parent app.

    Args:
        slug (str):
        run (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresAppRehearsal | Problem]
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
) -> PostgresAppRehearsal | Problem | None:
    """Read the app recovery verdict and cleanup status.

     Requires deployment and PostgreSQL read scopes for the parent app.

    Args:
        slug (str):
        run (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresAppRehearsal | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            run=run,
            client=client,
        )
    ).parsed
