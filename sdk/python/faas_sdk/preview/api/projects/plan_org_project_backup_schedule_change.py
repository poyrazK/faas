from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.plan_project_backup_schedule_change_request import PlanProjectBackupScheduleChangeRequest
from ...models.problem import Problem
from ...models.project_backup_schedule_change_plan import ProjectBackupScheduleChangePlan
from ...types import Response


def _get_kwargs(
    organization: str,
    slug: str,
    *,
    body: PlanProjectBackupScheduleChangeRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/projects/{slug}/backup-schedule-changes/plan".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ProjectBackupScheduleChangePlan | None:
    if response.status_code == 200:
        response_200 = ProjectBackupScheduleChangePlan.from_dict(response.json())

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
) -> Response[Problem | ProjectBackupScheduleChangePlan]:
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
    body: PlanProjectBackupScheduleChangeRequest,
) -> Response[Problem | ProjectBackupScheduleChangePlan]:
    """Review an exact PostgreSQL backup schedule change (organization scope).

     Record the current backup destination and verification settings with the proposed UTC start. The
    plan expires in ten minutes or at the proposed start. Requires project environment and PostgreSQL
    management access and write access to the existing private destination (organization backup schedule
    changes plan submit).

    Args:
        organization (str):
        slug (str):
        body (PlanProjectBackupScheduleChangeRequest): The requested schedule change and approved
            scope for a new review.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectBackupScheduleChangePlan]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        body=body,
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
    body: PlanProjectBackupScheduleChangeRequest,
) -> Problem | ProjectBackupScheduleChangePlan | None:
    """Review an exact PostgreSQL backup schedule change (organization scope).

     Record the current backup destination and verification settings with the proposed UTC start. The
    plan expires in ten minutes or at the proposed start. Requires project environment and PostgreSQL
    management access and write access to the existing private destination (organization backup schedule
    changes plan submit).

    Args:
        organization (str):
        slug (str):
        body (PlanProjectBackupScheduleChangeRequest): The requested schedule change and approved
            scope for a new review.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectBackupScheduleChangePlan
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: PlanProjectBackupScheduleChangeRequest,
) -> Response[Problem | ProjectBackupScheduleChangePlan]:
    """Review an exact PostgreSQL backup schedule change (organization scope).

     Record the current backup destination and verification settings with the proposed UTC start. The
    plan expires in ten minutes or at the proposed start. Requires project environment and PostgreSQL
    management access and write access to the existing private destination (organization backup schedule
    changes plan submit).

    Args:
        organization (str):
        slug (str):
        body (PlanProjectBackupScheduleChangeRequest): The requested schedule change and approved
            scope for a new review.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectBackupScheduleChangePlan]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: PlanProjectBackupScheduleChangeRequest,
) -> Problem | ProjectBackupScheduleChangePlan | None:
    """Review an exact PostgreSQL backup schedule change (organization scope).

     Record the current backup destination and verification settings with the proposed UTC start. The
    plan expires in ten minutes or at the proposed start. Requires project environment and PostgreSQL
    management access and write access to the existing private destination (organization backup schedule
    changes plan submit).

    Args:
        organization (str):
        slug (str):
        body (PlanProjectBackupScheduleChangeRequest): The requested schedule change and approved
            scope for a new review.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectBackupScheduleChangePlan
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            client=client,
            body=body,
        )
    ).parsed
