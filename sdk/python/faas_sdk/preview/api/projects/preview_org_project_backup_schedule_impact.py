from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.project_backup_schedule_impact import ProjectBackupScheduleImpact
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    *,
    database: str,
    daily_at_utc: str,
    environment_id: list[UUID] | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["database"] = database

    params["daily_at_utc"] = daily_at_utc

    json_environment_id: list[str] | Unset = UNSET
    if not isinstance(environment_id, Unset):
        json_environment_id = []
        for environment_id_item_data in environment_id:
            environment_id_item = str(environment_id_item_data)
            json_environment_id.append(environment_id_item)

    params["environment_id"] = json_environment_id

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/projects/{slug}/backup-schedule-impact".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ProjectBackupScheduleImpact | None:
    if response.status_code == 200:
        response_200 = ProjectBackupScheduleImpact.from_dict(response.json())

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
) -> Response[Problem | ProjectBackupScheduleImpact]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    database: str,
    daily_at_utc: str,
    environment_id: list[UUID] | Unset = UNSET,
) -> Response[Problem | ProjectBackupScheduleImpact]:
    """Compare a PostgreSQL backup schedule across protected project environments (organization scope).

     This operation applies to the selected organization.
    Compare one proposed daily UTC start against the current backup freshness
    deadline in each protected project environment that uses the database.
    Completion estimates use the current schedule's comparable runs.
    Requires project environment and PostgreSQL read access.

    Args:
        organization (str):
        slug (str):
        database (str):
        daily_at_utc (str):  Example: 02:00.
        environment_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectBackupScheduleImpact]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        database=database,
        daily_at_utc=daily_at_utc,
        environment_id=environment_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    database: str,
    daily_at_utc: str,
    environment_id: list[UUID] | Unset = UNSET,
) -> Problem | ProjectBackupScheduleImpact | None:
    """Compare a PostgreSQL backup schedule across protected project environments (organization scope).

     This operation applies to the selected organization.
    Compare one proposed daily UTC start against the current backup freshness
    deadline in each protected project environment that uses the database.
    Completion estimates use the current schedule's comparable runs.
    Requires project environment and PostgreSQL read access.

    Args:
        organization (str):
        slug (str):
        database (str):
        daily_at_utc (str):  Example: 02:00.
        environment_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectBackupScheduleImpact
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        client=client,
        database=database,
        daily_at_utc=daily_at_utc,
        environment_id=environment_id,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    database: str,
    daily_at_utc: str,
    environment_id: list[UUID] | Unset = UNSET,
) -> Response[Problem | ProjectBackupScheduleImpact]:
    """Compare a PostgreSQL backup schedule across protected project environments (organization scope).

     This operation applies to the selected organization.
    Compare one proposed daily UTC start against the current backup freshness
    deadline in each protected project environment that uses the database.
    Completion estimates use the current schedule's comparable runs.
    Requires project environment and PostgreSQL read access.

    Args:
        organization (str):
        slug (str):
        database (str):
        daily_at_utc (str):  Example: 02:00.
        environment_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectBackupScheduleImpact]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        database=database,
        daily_at_utc=daily_at_utc,
        environment_id=environment_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    database: str,
    daily_at_utc: str,
    environment_id: list[UUID] | Unset = UNSET,
) -> Problem | ProjectBackupScheduleImpact | None:
    """Compare a PostgreSQL backup schedule across protected project environments (organization scope).

     This operation applies to the selected organization.
    Compare one proposed daily UTC start against the current backup freshness
    deadline in each protected project environment that uses the database.
    Completion estimates use the current schedule's comparable runs.
    Requires project environment and PostgreSQL read access.

    Args:
        organization (str):
        slug (str):
        database (str):
        daily_at_utc (str):  Example: 02:00.
        environment_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectBackupScheduleImpact
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            client=client,
            database=database,
            daily_at_utc=daily_at_utc,
            environment_id=environment_id,
        )
    ).parsed
