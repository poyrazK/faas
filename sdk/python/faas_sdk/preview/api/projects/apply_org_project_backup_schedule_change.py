from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.apply_project_backup_schedule_change_request import ApplyProjectBackupScheduleChangeRequest
from ...models.problem import Problem
from ...models.project_backup_schedule_change_receipt import ProjectBackupScheduleChangeReceipt
from ...types import Response


def _get_kwargs(
    organization: str,
    slug: str,
    plan_id: UUID,
    *,
    body: ApplyProjectBackupScheduleChangeRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/projects/{slug}/backup-schedule-changes/{plan_id}/apply".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            plan_id=quote(str(plan_id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ProjectBackupScheduleChangeReceipt | None:
    if response.status_code == 200:
        response_200 = ProjectBackupScheduleChangeReceipt.from_dict(response.json())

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
) -> Response[Problem | ProjectBackupScheduleChangeReceipt]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    slug: str,
    plan_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ApplyProjectBackupScheduleChangeRequest,
) -> Response[Problem | ProjectBackupScheduleChangeReceipt]:
    """Apply a reviewed PostgreSQL backup schedule change (organization scope).

     Recheck the protected consumer scope and backup headroom and save the exact reviewed start. Retrying
    the same plan returns its original receipt. Requires current PostgreSQL management and private
    destination write access (organization backup schedule changes apply submit).

    Args:
        organization (str):
        slug (str):
        plan_id (UUID):
        body (ApplyProjectBackupScheduleChangeRequest): The exact database and approval digest for
            applying a reviewed schedule.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectBackupScheduleChangeReceipt]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        plan_id=plan_id,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    plan_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ApplyProjectBackupScheduleChangeRequest,
) -> Problem | ProjectBackupScheduleChangeReceipt | None:
    """Apply a reviewed PostgreSQL backup schedule change (organization scope).

     Recheck the protected consumer scope and backup headroom and save the exact reviewed start. Retrying
    the same plan returns its original receipt. Requires current PostgreSQL management and private
    destination write access (organization backup schedule changes apply submit).

    Args:
        organization (str):
        slug (str):
        plan_id (UUID):
        body (ApplyProjectBackupScheduleChangeRequest): The exact database and approval digest for
            applying a reviewed schedule.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectBackupScheduleChangeReceipt
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        plan_id=plan_id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    plan_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ApplyProjectBackupScheduleChangeRequest,
) -> Response[Problem | ProjectBackupScheduleChangeReceipt]:
    """Apply a reviewed PostgreSQL backup schedule change (organization scope).

     Recheck the protected consumer scope and backup headroom and save the exact reviewed start. Retrying
    the same plan returns its original receipt. Requires current PostgreSQL management and private
    destination write access (organization backup schedule changes apply submit).

    Args:
        organization (str):
        slug (str):
        plan_id (UUID):
        body (ApplyProjectBackupScheduleChangeRequest): The exact database and approval digest for
            applying a reviewed schedule.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectBackupScheduleChangeReceipt]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        plan_id=plan_id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    plan_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ApplyProjectBackupScheduleChangeRequest,
) -> Problem | ProjectBackupScheduleChangeReceipt | None:
    """Apply a reviewed PostgreSQL backup schedule change (organization scope).

     Recheck the protected consumer scope and backup headroom and save the exact reviewed start. Retrying
    the same plan returns its original receipt. Requires current PostgreSQL management and private
    destination write access (organization backup schedule changes apply submit).

    Args:
        organization (str):
        slug (str):
        plan_id (UUID):
        body (ApplyProjectBackupScheduleChangeRequest): The exact database and approval digest for
            applying a reviewed schedule.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectBackupScheduleChangeReceipt
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            plan_id=plan_id,
            client=client,
            body=body,
        )
    ).parsed
