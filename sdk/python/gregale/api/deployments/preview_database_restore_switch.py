import datetime
from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.database_restore_switch_preview import DatabaseRestoreSwitchPreview
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    database_id: UUID,
    name: str,
    point_in_time: datetime.datetime,
    scope: str | Unset = UNSET,
    rehearsal_run_id: UUID | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_database_id = str(database_id)
    params["database_id"] = json_database_id

    params["name"] = name

    json_point_in_time = point_in_time.isoformat()
    params["point_in_time"] = json_point_in_time

    params["scope"] = scope

    json_rehearsal_run_id: str | Unset = UNSET
    if not isinstance(rehearsal_run_id, Unset):
        json_rehearsal_run_id = str(rehearsal_run_id)
    params["rehearsal_run_id"] = json_rehearsal_run_id

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/database-switches/restore-preview".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> DatabaseRestoreSwitchPreview | Problem | None:
    if response.status_code == 200:
        response_200 = DatabaseRestoreSwitchPreview.from_dict(response.json())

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
) -> Response[DatabaseRestoreSwitchPreview | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    database_id: UUID,
    name: str,
    point_in_time: datetime.datetime,
    scope: str | Unset = UNSET,
    rehearsal_run_id: UUID | Unset = UNSET,
) -> Response[DatabaseRestoreSwitchPreview | Problem]:
    """Preview a point-in-time restore and app switch.

     Read the serving release, affected bindings, restore evidence and admission blockers. Needs
    apps:read and postgres:read. The preview leaves traffic and the database unchanged.

    Args:
        slug (str):
        database_id (UUID):
        name (str):
        point_in_time (datetime.datetime):
        scope (str | Unset):
        rehearsal_run_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DatabaseRestoreSwitchPreview | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        database_id=database_id,
        name=name,
        point_in_time=point_in_time,
        scope=scope,
        rehearsal_run_id=rehearsal_run_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    database_id: UUID,
    name: str,
    point_in_time: datetime.datetime,
    scope: str | Unset = UNSET,
    rehearsal_run_id: UUID | Unset = UNSET,
) -> DatabaseRestoreSwitchPreview | Problem | None:
    """Preview a point-in-time restore and app switch.

     Read the serving release, affected bindings, restore evidence and admission blockers. Needs
    apps:read and postgres:read. The preview leaves traffic and the database unchanged.

    Args:
        slug (str):
        database_id (UUID):
        name (str):
        point_in_time (datetime.datetime):
        scope (str | Unset):
        rehearsal_run_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DatabaseRestoreSwitchPreview | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        database_id=database_id,
        name=name,
        point_in_time=point_in_time,
        scope=scope,
        rehearsal_run_id=rehearsal_run_id,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    database_id: UUID,
    name: str,
    point_in_time: datetime.datetime,
    scope: str | Unset = UNSET,
    rehearsal_run_id: UUID | Unset = UNSET,
) -> Response[DatabaseRestoreSwitchPreview | Problem]:
    """Preview a point-in-time restore and app switch.

     Read the serving release, affected bindings, restore evidence and admission blockers. Needs
    apps:read and postgres:read. The preview leaves traffic and the database unchanged.

    Args:
        slug (str):
        database_id (UUID):
        name (str):
        point_in_time (datetime.datetime):
        scope (str | Unset):
        rehearsal_run_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DatabaseRestoreSwitchPreview | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        database_id=database_id,
        name=name,
        point_in_time=point_in_time,
        scope=scope,
        rehearsal_run_id=rehearsal_run_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    database_id: UUID,
    name: str,
    point_in_time: datetime.datetime,
    scope: str | Unset = UNSET,
    rehearsal_run_id: UUID | Unset = UNSET,
) -> DatabaseRestoreSwitchPreview | Problem | None:
    """Preview a point-in-time restore and app switch.

     Read the serving release, affected bindings, restore evidence and admission blockers. Needs
    apps:read and postgres:read. The preview leaves traffic and the database unchanged.

    Args:
        slug (str):
        database_id (UUID):
        name (str):
        point_in_time (datetime.datetime):
        scope (str | Unset):
        rehearsal_run_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DatabaseRestoreSwitchPreview | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            database_id=database_id,
            name=name,
            point_in_time=point_in_time,
            scope=scope,
            rehearsal_run_id=rehearsal_run_id,
        )
    ).parsed
