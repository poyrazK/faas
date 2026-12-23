from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.postgres_app_rehearsal_check import PostgresAppRehearsalCheck
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    database_id: UUID,
    scope: str | Unset = UNSET,
    max_age: str,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_database_id = str(database_id)
    params["database_id"] = json_database_id

    params["scope"] = scope

    params["max_age"] = max_age

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/postgres/app-recovery-rehearsals/check".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PostgresAppRehearsalCheck | Problem | None:
    if response.status_code == 200:
        response_200 = PostgresAppRehearsalCheck.from_dict(response.json())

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
) -> Response[PostgresAppRehearsalCheck | Problem]:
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
    database_id: UUID,
    scope: str | Unset = UNSET,
    max_age: str,
) -> Response[PostgresAppRehearsalCheck | Problem]:
    """Check current app recovery rehearsal evidence.

     Reads the latest attempt and last completed passing receipt for one bound database and environment
    lifetime. Requires app and PostgreSQL read access.

    Args:
        slug (str):
        database_id (UUID):
        scope (str | Unset):
        max_age (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresAppRehearsalCheck | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        database_id=database_id,
        scope=scope,
        max_age=max_age,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient,
    database_id: UUID,
    scope: str | Unset = UNSET,
    max_age: str,
) -> PostgresAppRehearsalCheck | Problem | None:
    """Check current app recovery rehearsal evidence.

     Reads the latest attempt and last completed passing receipt for one bound database and environment
    lifetime. Requires app and PostgreSQL read access.

    Args:
        slug (str):
        database_id (UUID):
        scope (str | Unset):
        max_age (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresAppRehearsalCheck | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        database_id=database_id,
        scope=scope,
        max_age=max_age,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient,
    database_id: UUID,
    scope: str | Unset = UNSET,
    max_age: str,
) -> Response[PostgresAppRehearsalCheck | Problem]:
    """Check current app recovery rehearsal evidence.

     Reads the latest attempt and last completed passing receipt for one bound database and environment
    lifetime. Requires app and PostgreSQL read access.

    Args:
        slug (str):
        database_id (UUID):
        scope (str | Unset):
        max_age (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresAppRehearsalCheck | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        database_id=database_id,
        scope=scope,
        max_age=max_age,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient,
    database_id: UUID,
    scope: str | Unset = UNSET,
    max_age: str,
) -> PostgresAppRehearsalCheck | Problem | None:
    """Check current app recovery rehearsal evidence.

     Reads the latest attempt and last completed passing receipt for one bound database and environment
    lifetime. Requires app and PostgreSQL read access.

    Args:
        slug (str):
        database_id (UUID):
        scope (str | Unset):
        max_age (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresAppRehearsalCheck | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            database_id=database_id,
            scope=scope,
            max_age=max_age,
        )
    ).parsed
