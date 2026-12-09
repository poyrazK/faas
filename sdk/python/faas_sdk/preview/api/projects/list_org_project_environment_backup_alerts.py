from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.project_environment_backup_alert_page import ProjectEnvironmentBackupAlertPage
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    *,
    limit: int | Unset = 10,
    cursor: str | Unset = UNSET,
    environment_id: list[UUID] | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["limit"] = limit

    params["cursor"] = cursor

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
        "url": "/v1/orgs/{organization}/projects/environments/backup-alerts".format(
            organization=quote(str(organization), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ProjectEnvironmentBackupAlertPage | None:
    if response.status_code == 200:
        response_200 = ProjectEnvironmentBackupAlertPage.from_dict(response.json())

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
) -> Response[Problem | ProjectEnvironmentBackupAlertPage]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    limit: int | Unset = 10,
    cursor: str | Unset = UNSET,
    environment_id: list[UUID] | Unset = UNSET,
) -> Response[Problem | ProjectEnvironmentBackupAlertPage]:
    """List active environment PostgreSQL backup alerts (organization scope).

     Recheck recorded alert candidates in the caller's organization and include available scheduled
    completion forecasts. Requires project environment and PostgreSQL read access and native PostgreSQL
    operations preview. Follow next_cursor even when the page has no items.

    Args:
        organization (str):
        limit (int | Unset):  Default: 10.
        cursor (str | Unset):
        environment_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectEnvironmentBackupAlertPage]
    """

    kwargs = _get_kwargs(
        organization=organization,
        limit=limit,
        cursor=cursor,
        environment_id=environment_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    limit: int | Unset = 10,
    cursor: str | Unset = UNSET,
    environment_id: list[UUID] | Unset = UNSET,
) -> Problem | ProjectEnvironmentBackupAlertPage | None:
    """List active environment PostgreSQL backup alerts (organization scope).

     Recheck recorded alert candidates in the caller's organization and include available scheduled
    completion forecasts. Requires project environment and PostgreSQL read access and native PostgreSQL
    operations preview. Follow next_cursor even when the page has no items.

    Args:
        organization (str):
        limit (int | Unset):  Default: 10.
        cursor (str | Unset):
        environment_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectEnvironmentBackupAlertPage
    """

    return sync_detailed(
        organization=organization,
        client=client,
        limit=limit,
        cursor=cursor,
        environment_id=environment_id,
    ).parsed


async def asyncio_detailed(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    limit: int | Unset = 10,
    cursor: str | Unset = UNSET,
    environment_id: list[UUID] | Unset = UNSET,
) -> Response[Problem | ProjectEnvironmentBackupAlertPage]:
    """List active environment PostgreSQL backup alerts (organization scope).

     Recheck recorded alert candidates in the caller's organization and include available scheduled
    completion forecasts. Requires project environment and PostgreSQL read access and native PostgreSQL
    operations preview. Follow next_cursor even when the page has no items.

    Args:
        organization (str):
        limit (int | Unset):  Default: 10.
        cursor (str | Unset):
        environment_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectEnvironmentBackupAlertPage]
    """

    kwargs = _get_kwargs(
        organization=organization,
        limit=limit,
        cursor=cursor,
        environment_id=environment_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    limit: int | Unset = 10,
    cursor: str | Unset = UNSET,
    environment_id: list[UUID] | Unset = UNSET,
) -> Problem | ProjectEnvironmentBackupAlertPage | None:
    """List active environment PostgreSQL backup alerts (organization scope).

     Recheck recorded alert candidates in the caller's organization and include available scheduled
    completion forecasts. Requires project environment and PostgreSQL read access and native PostgreSQL
    operations preview. Follow next_cursor even when the page has no items.

    Args:
        organization (str):
        limit (int | Unset):  Default: 10.
        cursor (str | Unset):
        environment_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectEnvironmentBackupAlertPage
    """

    return (
        await asyncio_detailed(
            organization=organization,
            client=client,
            limit=limit,
            cursor=cursor,
            environment_id=environment_id,
        )
    ).parsed
