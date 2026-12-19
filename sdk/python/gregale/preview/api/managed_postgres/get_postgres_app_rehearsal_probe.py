from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.postgres_app_rehearsal_probe import PostgresAppRehearsalProbe
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    run: UUID,
    *,
    database_id: UUID,
    scope: str | Unset = UNSET,
    project_id: UUID | Unset = UNSET,
    environment_id: UUID | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_database_id = str(database_id)
    params["database_id"] = json_database_id

    params["scope"] = scope

    json_project_id: str | Unset = UNSET
    if not isinstance(project_id, Unset):
        json_project_id = str(project_id)
    params["project_id"] = json_project_id

    json_environment_id: str | Unset = UNSET
    if not isinstance(environment_id, Unset):
        json_environment_id = str(environment_id)
    params["environment_id"] = json_environment_id

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/postgres/app-recovery-rehearsals/{run}/probe".format(
            slug=quote(str(slug), safe=""),
            run=quote(str(run), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PostgresAppRehearsalProbe | Problem | None:
    if response.status_code == 200:
        response_200 = PostgresAppRehearsalProbe.from_dict(response.json())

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
) -> Response[PostgresAppRehearsalProbe | Problem]:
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
    database_id: UUID,
    scope: str | Unset = UNSET,
    project_id: UUID | Unset = UNSET,
    environment_id: UUID | Unset = UNSET,
) -> Response[PostgresAppRehearsalProbe | Problem]:
    """Read a reusable app recovery rehearsal probe.

     Reads the saved path and expected body hash from a passing rehearsal with completed cleanup for the
    same bound database and exact app environment.

    Args:
        slug (str):
        run (UUID):
        database_id (UUID):
        scope (str | Unset):
        project_id (UUID | Unset):
        environment_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresAppRehearsalProbe | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        run=run,
        database_id=database_id,
        scope=scope,
        project_id=project_id,
        environment_id=environment_id,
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
    database_id: UUID,
    scope: str | Unset = UNSET,
    project_id: UUID | Unset = UNSET,
    environment_id: UUID | Unset = UNSET,
) -> PostgresAppRehearsalProbe | Problem | None:
    """Read a reusable app recovery rehearsal probe.

     Reads the saved path and expected body hash from a passing rehearsal with completed cleanup for the
    same bound database and exact app environment.

    Args:
        slug (str):
        run (UUID):
        database_id (UUID):
        scope (str | Unset):
        project_id (UUID | Unset):
        environment_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresAppRehearsalProbe | Problem
    """

    return sync_detailed(
        slug=slug,
        run=run,
        client=client,
        database_id=database_id,
        scope=scope,
        project_id=project_id,
        environment_id=environment_id,
    ).parsed


async def asyncio_detailed(
    slug: str,
    run: UUID,
    *,
    client: AuthenticatedClient,
    database_id: UUID,
    scope: str | Unset = UNSET,
    project_id: UUID | Unset = UNSET,
    environment_id: UUID | Unset = UNSET,
) -> Response[PostgresAppRehearsalProbe | Problem]:
    """Read a reusable app recovery rehearsal probe.

     Reads the saved path and expected body hash from a passing rehearsal with completed cleanup for the
    same bound database and exact app environment.

    Args:
        slug (str):
        run (UUID):
        database_id (UUID):
        scope (str | Unset):
        project_id (UUID | Unset):
        environment_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresAppRehearsalProbe | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        run=run,
        database_id=database_id,
        scope=scope,
        project_id=project_id,
        environment_id=environment_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    run: UUID,
    *,
    client: AuthenticatedClient,
    database_id: UUID,
    scope: str | Unset = UNSET,
    project_id: UUID | Unset = UNSET,
    environment_id: UUID | Unset = UNSET,
) -> PostgresAppRehearsalProbe | Problem | None:
    """Read a reusable app recovery rehearsal probe.

     Reads the saved path and expected body hash from a passing rehearsal with completed cleanup for the
    same bound database and exact app environment.

    Args:
        slug (str):
        run (UUID):
        database_id (UUID):
        scope (str | Unset):
        project_id (UUID | Unset):
        environment_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresAppRehearsalProbe | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            run=run,
            client=client,
            database_id=database_id,
            scope=scope,
            project_id=project_id,
            environment_id=environment_id,
        )
    ).parsed
