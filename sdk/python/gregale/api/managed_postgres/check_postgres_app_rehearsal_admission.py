import datetime
from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.postgres_app_rehearsal_admission import PostgresAppRehearsalAdmission
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    app_id: UUID,
    deployment_id: str,
    configuration_hash: str,
    source_database_id: UUID,
    source_binding_id: UUID,
    environment_key: str,
    point_in_time: datetime.datetime,
    scope: str | Unset = UNSET,
    project_id: UUID | Unset = UNSET,
    environment_id: UUID | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_app_id = str(app_id)
    params["app_id"] = json_app_id

    params["deployment_id"] = deployment_id

    params["configuration_hash"] = configuration_hash

    json_source_database_id = str(source_database_id)
    params["source_database_id"] = json_source_database_id

    json_source_binding_id = str(source_binding_id)
    params["source_binding_id"] = json_source_binding_id

    params["environment_key"] = environment_key

    json_point_in_time = point_in_time.isoformat()
    params["point_in_time"] = json_point_in_time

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
        "url": "/v1/apps/{slug}/postgres/app-recovery-rehearsals/preflight".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PostgresAppRehearsalAdmission | Problem | None:
    if response.status_code == 200:
        response_200 = PostgresAppRehearsalAdmission.from_dict(response.json())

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

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[PostgresAppRehearsalAdmission | Problem]:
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
    app_id: UUID,
    deployment_id: str,
    configuration_hash: str,
    source_database_id: UUID,
    source_binding_id: UUID,
    environment_key: str,
    point_in_time: datetime.datetime,
    scope: str | Unset = UNSET,
    project_id: UUID | Unset = UNSET,
    environment_id: UUID | Unset = UNSET,
) -> Response[PostgresAppRehearsalAdmission | Problem]:
    """Check hosted admission for a reviewed Postgres app recovery rehearsal.

     Reads the hosted runner, app release, binding and developer environment capacity without
    reservations. Use with the restore drill plan to check the restore point and branch capacity. Named
    scopes require the reviewed project and environment IDs.

    Args:
        slug (str):
        app_id (UUID):
        deployment_id (str):
        configuration_hash (str):
        source_database_id (UUID):
        source_binding_id (UUID):
        environment_key (str):
        point_in_time (datetime.datetime):
        scope (str | Unset):
        project_id (UUID | Unset):
        environment_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresAppRehearsalAdmission | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        app_id=app_id,
        deployment_id=deployment_id,
        configuration_hash=configuration_hash,
        source_database_id=source_database_id,
        source_binding_id=source_binding_id,
        environment_key=environment_key,
        point_in_time=point_in_time,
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
    *,
    client: AuthenticatedClient,
    app_id: UUID,
    deployment_id: str,
    configuration_hash: str,
    source_database_id: UUID,
    source_binding_id: UUID,
    environment_key: str,
    point_in_time: datetime.datetime,
    scope: str | Unset = UNSET,
    project_id: UUID | Unset = UNSET,
    environment_id: UUID | Unset = UNSET,
) -> PostgresAppRehearsalAdmission | Problem | None:
    """Check hosted admission for a reviewed Postgres app recovery rehearsal.

     Reads the hosted runner, app release, binding and developer environment capacity without
    reservations. Use with the restore drill plan to check the restore point and branch capacity. Named
    scopes require the reviewed project and environment IDs.

    Args:
        slug (str):
        app_id (UUID):
        deployment_id (str):
        configuration_hash (str):
        source_database_id (UUID):
        source_binding_id (UUID):
        environment_key (str):
        point_in_time (datetime.datetime):
        scope (str | Unset):
        project_id (UUID | Unset):
        environment_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresAppRehearsalAdmission | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        app_id=app_id,
        deployment_id=deployment_id,
        configuration_hash=configuration_hash,
        source_database_id=source_database_id,
        source_binding_id=source_binding_id,
        environment_key=environment_key,
        point_in_time=point_in_time,
        scope=scope,
        project_id=project_id,
        environment_id=environment_id,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient,
    app_id: UUID,
    deployment_id: str,
    configuration_hash: str,
    source_database_id: UUID,
    source_binding_id: UUID,
    environment_key: str,
    point_in_time: datetime.datetime,
    scope: str | Unset = UNSET,
    project_id: UUID | Unset = UNSET,
    environment_id: UUID | Unset = UNSET,
) -> Response[PostgresAppRehearsalAdmission | Problem]:
    """Check hosted admission for a reviewed Postgres app recovery rehearsal.

     Reads the hosted runner, app release, binding and developer environment capacity without
    reservations. Use with the restore drill plan to check the restore point and branch capacity. Named
    scopes require the reviewed project and environment IDs.

    Args:
        slug (str):
        app_id (UUID):
        deployment_id (str):
        configuration_hash (str):
        source_database_id (UUID):
        source_binding_id (UUID):
        environment_key (str):
        point_in_time (datetime.datetime):
        scope (str | Unset):
        project_id (UUID | Unset):
        environment_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresAppRehearsalAdmission | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        app_id=app_id,
        deployment_id=deployment_id,
        configuration_hash=configuration_hash,
        source_database_id=source_database_id,
        source_binding_id=source_binding_id,
        environment_key=environment_key,
        point_in_time=point_in_time,
        scope=scope,
        project_id=project_id,
        environment_id=environment_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient,
    app_id: UUID,
    deployment_id: str,
    configuration_hash: str,
    source_database_id: UUID,
    source_binding_id: UUID,
    environment_key: str,
    point_in_time: datetime.datetime,
    scope: str | Unset = UNSET,
    project_id: UUID | Unset = UNSET,
    environment_id: UUID | Unset = UNSET,
) -> PostgresAppRehearsalAdmission | Problem | None:
    """Check hosted admission for a reviewed Postgres app recovery rehearsal.

     Reads the hosted runner, app release, binding and developer environment capacity without
    reservations. Use with the restore drill plan to check the restore point and branch capacity. Named
    scopes require the reviewed project and environment IDs.

    Args:
        slug (str):
        app_id (UUID):
        deployment_id (str):
        configuration_hash (str):
        source_database_id (UUID):
        source_binding_id (UUID):
        environment_key (str):
        point_in_time (datetime.datetime):
        scope (str | Unset):
        project_id (UUID | Unset):
        environment_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresAppRehearsalAdmission | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            app_id=app_id,
            deployment_id=deployment_id,
            configuration_hash=configuration_hash,
            source_database_id=source_database_id,
            source_binding_id=source_binding_id,
            environment_key=environment_key,
            point_in_time=point_in_time,
            scope=scope,
            project_id=project_id,
            environment_id=environment_id,
        )
    ).parsed
