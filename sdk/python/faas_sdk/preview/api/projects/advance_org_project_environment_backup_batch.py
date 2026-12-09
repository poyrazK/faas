from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.project_environment_backup_batch import ProjectEnvironmentBackupBatch
from ...models.start_project_environment_backup_batch_request import StartProjectEnvironmentBackupBatchRequest
from ...types import Response


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    batch_id: UUID,
    *,
    body: StartProjectEnvironmentBackupBatchRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/backup-refreshes/{batch_id}".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            batch_id=quote(str(batch_id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ProjectEnvironmentBackupBatch:
    if response.status_code == 202:
        response_202 = ProjectEnvironmentBackupBatch.from_dict(response.json())

        return response_202

    if response.status_code == 428:
        response_428 = Problem.from_dict(response.json())

        return response_428

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ProjectEnvironmentBackupBatch]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    slug: str,
    environment: str,
    batch_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: StartProjectEnvironmentBackupBatchRequest,
) -> Response[Problem | ProjectEnvironmentBackupBatch]:
    """Approve or advance the same reviewed backup refresh batch (organization scope).

     Start at most one exact child operation after approval and a capacity check. Use the same batch ID
    and digest after approval, between child operations, or after reconnecting. For a plan that includes
    at-risk backups, send include_at_risk on the first submission and on approval retries. Human
    approval is required for a new agent request (organization backup refreshes submit).

    Args:
        organization (str):
        slug (str):
        environment (str):
        batch_id (UUID):
        body (StartProjectEnvironmentBackupBatchRequest): The reviewed digest and options for
            admitting a backup refresh batch.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectEnvironmentBackupBatch]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        batch_id=batch_id,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    environment: str,
    batch_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: StartProjectEnvironmentBackupBatchRequest,
) -> Problem | ProjectEnvironmentBackupBatch | None:
    """Approve or advance the same reviewed backup refresh batch (organization scope).

     Start at most one exact child operation after approval and a capacity check. Use the same batch ID
    and digest after approval, between child operations, or after reconnecting. For a plan that includes
    at-risk backups, send include_at_risk on the first submission and on approval retries. Human
    approval is required for a new agent request (organization backup refreshes submit).

    Args:
        organization (str):
        slug (str):
        environment (str):
        batch_id (UUID):
        body (StartProjectEnvironmentBackupBatchRequest): The reviewed digest and options for
            admitting a backup refresh batch.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectEnvironmentBackupBatch
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        batch_id=batch_id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    batch_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: StartProjectEnvironmentBackupBatchRequest,
) -> Response[Problem | ProjectEnvironmentBackupBatch]:
    """Approve or advance the same reviewed backup refresh batch (organization scope).

     Start at most one exact child operation after approval and a capacity check. Use the same batch ID
    and digest after approval, between child operations, or after reconnecting. For a plan that includes
    at-risk backups, send include_at_risk on the first submission and on approval retries. Human
    approval is required for a new agent request (organization backup refreshes submit).

    Args:
        organization (str):
        slug (str):
        environment (str):
        batch_id (UUID):
        body (StartProjectEnvironmentBackupBatchRequest): The reviewed digest and options for
            admitting a backup refresh batch.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectEnvironmentBackupBatch]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        batch_id=batch_id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    batch_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: StartProjectEnvironmentBackupBatchRequest,
) -> Problem | ProjectEnvironmentBackupBatch | None:
    """Approve or advance the same reviewed backup refresh batch (organization scope).

     Start at most one exact child operation after approval and a capacity check. Use the same batch ID
    and digest after approval, between child operations, or after reconnecting. For a plan that includes
    at-risk backups, send include_at_risk on the first submission and on approval retries. Human
    approval is required for a new agent request (organization backup refreshes submit).

    Args:
        organization (str):
        slug (str):
        environment (str):
        batch_id (UUID):
        body (StartProjectEnvironmentBackupBatchRequest): The reviewed digest and options for
            admitting a backup refresh batch.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectEnvironmentBackupBatch
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            batch_id=batch_id,
            client=client,
            body=body,
        )
    ).parsed
