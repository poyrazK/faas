from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.project_backup_schedule_recommendations import ProjectBackupScheduleRecommendations
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    *,
    database: str,
    window_utc: str,
    minimum_headroom_seconds: int | Unset = 0,
    environment_id: list[UUID] | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["database"] = database

    params["window_utc"] = window_utc

    params["minimum_headroom_seconds"] = minimum_headroom_seconds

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
        "url": "/v1/orgs/{organization}/projects/{slug}/backup-schedule-recommendations".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ProjectBackupScheduleRecommendations | None:
    if response.status_code == 200:
        response_200 = ProjectBackupScheduleRecommendations.from_dict(response.json())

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
) -> Response[Problem | ProjectBackupScheduleRecommendations]:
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
    window_utc: str,
    minimum_headroom_seconds: int | Unset = 0,
    environment_id: list[UUID] | Unset = UNSET,
) -> Response[Problem | ProjectBackupScheduleRecommendations]:
    """Recommend a PostgreSQL backup schedule time within a UTC window (organization scope).

     This operation applies to the selected organization.
    Compare candidate UTC starts against one snapshot of the backup freshness
    deadlines in protected project environments that use the database.
    Candidates include both window endpoints and every 30 minutes from the
    window start. An end earlier than the start crosses midnight. The
    recommendation requires sufficient projected headroom and complete
    evidence for the selected scope.
    Requires project environment and PostgreSQL read access.

    Args:
        organization (str):
        slug (str):
        database (str):
        window_utc (str):  Example: 00:00-06:00.
        minimum_headroom_seconds (int | Unset):  Default: 0.
        environment_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectBackupScheduleRecommendations]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        database=database,
        window_utc=window_utc,
        minimum_headroom_seconds=minimum_headroom_seconds,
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
    window_utc: str,
    minimum_headroom_seconds: int | Unset = 0,
    environment_id: list[UUID] | Unset = UNSET,
) -> Problem | ProjectBackupScheduleRecommendations | None:
    """Recommend a PostgreSQL backup schedule time within a UTC window (organization scope).

     This operation applies to the selected organization.
    Compare candidate UTC starts against one snapshot of the backup freshness
    deadlines in protected project environments that use the database.
    Candidates include both window endpoints and every 30 minutes from the
    window start. An end earlier than the start crosses midnight. The
    recommendation requires sufficient projected headroom and complete
    evidence for the selected scope.
    Requires project environment and PostgreSQL read access.

    Args:
        organization (str):
        slug (str):
        database (str):
        window_utc (str):  Example: 00:00-06:00.
        minimum_headroom_seconds (int | Unset):  Default: 0.
        environment_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectBackupScheduleRecommendations
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        client=client,
        database=database,
        window_utc=window_utc,
        minimum_headroom_seconds=minimum_headroom_seconds,
        environment_id=environment_id,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    database: str,
    window_utc: str,
    minimum_headroom_seconds: int | Unset = 0,
    environment_id: list[UUID] | Unset = UNSET,
) -> Response[Problem | ProjectBackupScheduleRecommendations]:
    """Recommend a PostgreSQL backup schedule time within a UTC window (organization scope).

     This operation applies to the selected organization.
    Compare candidate UTC starts against one snapshot of the backup freshness
    deadlines in protected project environments that use the database.
    Candidates include both window endpoints and every 30 minutes from the
    window start. An end earlier than the start crosses midnight. The
    recommendation requires sufficient projected headroom and complete
    evidence for the selected scope.
    Requires project environment and PostgreSQL read access.

    Args:
        organization (str):
        slug (str):
        database (str):
        window_utc (str):  Example: 00:00-06:00.
        minimum_headroom_seconds (int | Unset):  Default: 0.
        environment_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectBackupScheduleRecommendations]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        database=database,
        window_utc=window_utc,
        minimum_headroom_seconds=minimum_headroom_seconds,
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
    window_utc: str,
    minimum_headroom_seconds: int | Unset = 0,
    environment_id: list[UUID] | Unset = UNSET,
) -> Problem | ProjectBackupScheduleRecommendations | None:
    """Recommend a PostgreSQL backup schedule time within a UTC window (organization scope).

     This operation applies to the selected organization.
    Compare candidate UTC starts against one snapshot of the backup freshness
    deadlines in protected project environments that use the database.
    Candidates include both window endpoints and every 30 minutes from the
    window start. An end earlier than the start crosses midnight. The
    recommendation requires sufficient projected headroom and complete
    evidence for the selected scope.
    Requires project environment and PostgreSQL read access.

    Args:
        organization (str):
        slug (str):
        database (str):
        window_utc (str):  Example: 00:00-06:00.
        minimum_headroom_seconds (int | Unset):  Default: 0.
        environment_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectBackupScheduleRecommendations
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            client=client,
            database=database,
            window_utc=window_utc,
            minimum_headroom_seconds=minimum_headroom_seconds,
            environment_id=environment_id,
        )
    ).parsed
