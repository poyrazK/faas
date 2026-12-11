from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.project_backup_schedule_issue_page import ProjectBackupScheduleIssuePage
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    *,
    limit: int | Unset = 10,
    cursor: str | Unset = UNSET,
    diagnose: bool | Unset = False,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["limit"] = limit

    params["cursor"] = cursor

    params["diagnose"] = diagnose

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/projects/{slug}/backup-schedule-issues".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ProjectBackupScheduleIssuePage | None:
    if response.status_code == 200:
        response_200 = ProjectBackupScheduleIssuePage.from_dict(response.json())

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
) -> Response[Problem | ProjectBackupScheduleIssuePage]:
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
    limit: int | Unset = 10,
    cursor: str | Unset = UNSET,
    diagnose: bool | Unset = False,
) -> Response[Problem | ProjectBackupScheduleIssuePage]:
    """List first-backup issues for current reviewed PostgreSQL schedule revisions (organization scope).

     This operation applies to the selected organization.
    Returns failed or unavailable first-backup evidence and overdue
    pending runs for current reviewed schedule revisions in one project,
    newest applied first.
    Requires project environment and PostgreSQL read access. The limit
    bounds schedule candidates. Continue with next_cursor even when a
    page has no issues.

    Args:
        organization (str):
        slug (str):
        limit (int | Unset):  Default: 10.
        cursor (str | Unset):
        diagnose (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectBackupScheduleIssuePage]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        limit=limit,
        cursor=cursor,
        diagnose=diagnose,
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
    limit: int | Unset = 10,
    cursor: str | Unset = UNSET,
    diagnose: bool | Unset = False,
) -> Problem | ProjectBackupScheduleIssuePage | None:
    """List first-backup issues for current reviewed PostgreSQL schedule revisions (organization scope).

     This operation applies to the selected organization.
    Returns failed or unavailable first-backup evidence and overdue
    pending runs for current reviewed schedule revisions in one project,
    newest applied first.
    Requires project environment and PostgreSQL read access. The limit
    bounds schedule candidates. Continue with next_cursor even when a
    page has no issues.

    Args:
        organization (str):
        slug (str):
        limit (int | Unset):  Default: 10.
        cursor (str | Unset):
        diagnose (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectBackupScheduleIssuePage
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        client=client,
        limit=limit,
        cursor=cursor,
        diagnose=diagnose,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    limit: int | Unset = 10,
    cursor: str | Unset = UNSET,
    diagnose: bool | Unset = False,
) -> Response[Problem | ProjectBackupScheduleIssuePage]:
    """List first-backup issues for current reviewed PostgreSQL schedule revisions (organization scope).

     This operation applies to the selected organization.
    Returns failed or unavailable first-backup evidence and overdue
    pending runs for current reviewed schedule revisions in one project,
    newest applied first.
    Requires project environment and PostgreSQL read access. The limit
    bounds schedule candidates. Continue with next_cursor even when a
    page has no issues.

    Args:
        organization (str):
        slug (str):
        limit (int | Unset):  Default: 10.
        cursor (str | Unset):
        diagnose (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectBackupScheduleIssuePage]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        limit=limit,
        cursor=cursor,
        diagnose=diagnose,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    limit: int | Unset = 10,
    cursor: str | Unset = UNSET,
    diagnose: bool | Unset = False,
) -> Problem | ProjectBackupScheduleIssuePage | None:
    """List first-backup issues for current reviewed PostgreSQL schedule revisions (organization scope).

     This operation applies to the selected organization.
    Returns failed or unavailable first-backup evidence and overdue
    pending runs for current reviewed schedule revisions in one project,
    newest applied first.
    Requires project environment and PostgreSQL read access. The limit
    bounds schedule candidates. Continue with next_cursor even when a
    page has no issues.

    Args:
        organization (str):
        slug (str):
        limit (int | Unset):  Default: 10.
        cursor (str | Unset):
        diagnose (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectBackupScheduleIssuePage
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            client=client,
            limit=limit,
            cursor=cursor,
            diagnose=diagnose,
        )
    ).parsed
