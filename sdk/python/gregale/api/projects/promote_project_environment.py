from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.project_environment_promotion_response import ProjectEnvironmentPromotionResponse
from ...models.promote_project_environment_request import PromoteProjectEnvironmentRequest
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    environment: str,
    *,
    body: PromoteProjectEnvironmentRequest,
    idempotency_key: str,
    environment_promotion_attempt_id: str | Unset = UNSET,
    environment_promotion_request_hash: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    headers["Idempotency-Key"] = idempotency_key

    if not isinstance(environment_promotion_attempt_id, Unset):
        headers["Environment-Promotion-Attempt-ID"] = environment_promotion_attempt_id

    if not isinstance(environment_promotion_request_hash, Unset):
        headers["Environment-Promotion-Request-Hash"] = environment_promotion_request_hash

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/projects/{slug}/environments/{environment}/promote".format(
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ProjectEnvironmentPromotionResponse | None:
    if response.status_code == 200:
        response_200 = ProjectEnvironmentPromotionResponse.from_dict(response.json())

        return response_200

    if response.status_code == 202:
        response_202 = ProjectEnvironmentPromotionResponse.from_dict(response.json())

        return response_202

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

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
) -> Response[Problem | ProjectEnvironmentPromotionResponse]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    body: PromoteProjectEnvironmentRequest,
    idempotency_key: str,
    environment_promotion_attempt_id: str | Unset = UNSET,
    environment_promotion_request_hash: str | Unset = UNSET,
) -> Response[Problem | ProjectEnvironmentPromotionResponse]:
    """Execute a guarded promotion between project environments.

     Revalidates the supplied promotion token against current live
    deployments and environment configuration before promoting immutable
    source artifacts. Protected targets also require an approval token
    issued for that exact promotion. After cutover, the recorded target
    deployments are compared with the source release. This sends no
    request to the application; set `verify` in the preview for HTTP
    health checks. A failed comparison rolls back the promotion. Target
    configuration remains target-scoped unless the token was created with
    `sync_config=true`; secrets are never copied from the source environment.
    A health-gated promotion returns 202 with status=running. A leased worker
    checks dark candidates in the destination before atomic cutover, then
    requires fresh post-cutover health. Check the promotion status endpoint
    for phase, evidence, deadline and any guarded automatic rollback.
    Excess verified promotions wait durably with health.phase=queued and an
    admission receipt for at most 15 minutes. Dispatch revalidates the approved
    intent before preparing workloads and starts a fresh health window.
    A full waiting queue returns 429 (project_promotion_queue_full) with
    Retry-After; no operation is accepted and approval remains available.
    When the preview token contains a reviewed PostgreSQL schema manifest,
    admission rechecks the current schema. Queued dispatch checks the
    same manifest before workloads start. Read the schema_receipt in promotion
    status. Database details require managed PostgreSQL read access. Admission
    failures include promotion_schema_check and retryable in the Problem.

    Args:
        slug (str):
        environment (str):
        idempotency_key (str):
        environment_promotion_attempt_id (str | Unset):
        environment_promotion_request_hash (str | Unset):
        body (PromoteProjectEnvironmentRequest): Request to execute one exact environment
            promotion.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectEnvironmentPromotionResponse]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        body=body,
        idempotency_key=idempotency_key,
        environment_promotion_attempt_id=environment_promotion_attempt_id,
        environment_promotion_request_hash=environment_promotion_request_hash,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    body: PromoteProjectEnvironmentRequest,
    idempotency_key: str,
    environment_promotion_attempt_id: str | Unset = UNSET,
    environment_promotion_request_hash: str | Unset = UNSET,
) -> Problem | ProjectEnvironmentPromotionResponse | None:
    """Execute a guarded promotion between project environments.

     Revalidates the supplied promotion token against current live
    deployments and environment configuration before promoting immutable
    source artifacts. Protected targets also require an approval token
    issued for that exact promotion. After cutover, the recorded target
    deployments are compared with the source release. This sends no
    request to the application; set `verify` in the preview for HTTP
    health checks. A failed comparison rolls back the promotion. Target
    configuration remains target-scoped unless the token was created with
    `sync_config=true`; secrets are never copied from the source environment.
    A health-gated promotion returns 202 with status=running. A leased worker
    checks dark candidates in the destination before atomic cutover, then
    requires fresh post-cutover health. Check the promotion status endpoint
    for phase, evidence, deadline and any guarded automatic rollback.
    Excess verified promotions wait durably with health.phase=queued and an
    admission receipt for at most 15 minutes. Dispatch revalidates the approved
    intent before preparing workloads and starts a fresh health window.
    A full waiting queue returns 429 (project_promotion_queue_full) with
    Retry-After; no operation is accepted and approval remains available.
    When the preview token contains a reviewed PostgreSQL schema manifest,
    admission rechecks the current schema. Queued dispatch checks the
    same manifest before workloads start. Read the schema_receipt in promotion
    status. Database details require managed PostgreSQL read access. Admission
    failures include promotion_schema_check and retryable in the Problem.

    Args:
        slug (str):
        environment (str):
        idempotency_key (str):
        environment_promotion_attempt_id (str | Unset):
        environment_promotion_request_hash (str | Unset):
        body (PromoteProjectEnvironmentRequest): Request to execute one exact environment
            promotion.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectEnvironmentPromotionResponse
    """

    return sync_detailed(
        slug=slug,
        environment=environment,
        client=client,
        body=body,
        idempotency_key=idempotency_key,
        environment_promotion_attempt_id=environment_promotion_attempt_id,
        environment_promotion_request_hash=environment_promotion_request_hash,
    ).parsed


async def asyncio_detailed(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    body: PromoteProjectEnvironmentRequest,
    idempotency_key: str,
    environment_promotion_attempt_id: str | Unset = UNSET,
    environment_promotion_request_hash: str | Unset = UNSET,
) -> Response[Problem | ProjectEnvironmentPromotionResponse]:
    """Execute a guarded promotion between project environments.

     Revalidates the supplied promotion token against current live
    deployments and environment configuration before promoting immutable
    source artifacts. Protected targets also require an approval token
    issued for that exact promotion. After cutover, the recorded target
    deployments are compared with the source release. This sends no
    request to the application; set `verify` in the preview for HTTP
    health checks. A failed comparison rolls back the promotion. Target
    configuration remains target-scoped unless the token was created with
    `sync_config=true`; secrets are never copied from the source environment.
    A health-gated promotion returns 202 with status=running. A leased worker
    checks dark candidates in the destination before atomic cutover, then
    requires fresh post-cutover health. Check the promotion status endpoint
    for phase, evidence, deadline and any guarded automatic rollback.
    Excess verified promotions wait durably with health.phase=queued and an
    admission receipt for at most 15 minutes. Dispatch revalidates the approved
    intent before preparing workloads and starts a fresh health window.
    A full waiting queue returns 429 (project_promotion_queue_full) with
    Retry-After; no operation is accepted and approval remains available.
    When the preview token contains a reviewed PostgreSQL schema manifest,
    admission rechecks the current schema. Queued dispatch checks the
    same manifest before workloads start. Read the schema_receipt in promotion
    status. Database details require managed PostgreSQL read access. Admission
    failures include promotion_schema_check and retryable in the Problem.

    Args:
        slug (str):
        environment (str):
        idempotency_key (str):
        environment_promotion_attempt_id (str | Unset):
        environment_promotion_request_hash (str | Unset):
        body (PromoteProjectEnvironmentRequest): Request to execute one exact environment
            promotion.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectEnvironmentPromotionResponse]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        body=body,
        idempotency_key=idempotency_key,
        environment_promotion_attempt_id=environment_promotion_attempt_id,
        environment_promotion_request_hash=environment_promotion_request_hash,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    body: PromoteProjectEnvironmentRequest,
    idempotency_key: str,
    environment_promotion_attempt_id: str | Unset = UNSET,
    environment_promotion_request_hash: str | Unset = UNSET,
) -> Problem | ProjectEnvironmentPromotionResponse | None:
    """Execute a guarded promotion between project environments.

     Revalidates the supplied promotion token against current live
    deployments and environment configuration before promoting immutable
    source artifacts. Protected targets also require an approval token
    issued for that exact promotion. After cutover, the recorded target
    deployments are compared with the source release. This sends no
    request to the application; set `verify` in the preview for HTTP
    health checks. A failed comparison rolls back the promotion. Target
    configuration remains target-scoped unless the token was created with
    `sync_config=true`; secrets are never copied from the source environment.
    A health-gated promotion returns 202 with status=running. A leased worker
    checks dark candidates in the destination before atomic cutover, then
    requires fresh post-cutover health. Check the promotion status endpoint
    for phase, evidence, deadline and any guarded automatic rollback.
    Excess verified promotions wait durably with health.phase=queued and an
    admission receipt for at most 15 minutes. Dispatch revalidates the approved
    intent before preparing workloads and starts a fresh health window.
    A full waiting queue returns 429 (project_promotion_queue_full) with
    Retry-After; no operation is accepted and approval remains available.
    When the preview token contains a reviewed PostgreSQL schema manifest,
    admission rechecks the current schema. Queued dispatch checks the
    same manifest before workloads start. Read the schema_receipt in promotion
    status. Database details require managed PostgreSQL read access. Admission
    failures include promotion_schema_check and retryable in the Problem.

    Args:
        slug (str):
        environment (str):
        idempotency_key (str):
        environment_promotion_attempt_id (str | Unset):
        environment_promotion_request_hash (str | Unset):
        body (PromoteProjectEnvironmentRequest): Request to execute one exact environment
            promotion.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectEnvironmentPromotionResponse
    """

    return (
        await asyncio_detailed(
            slug=slug,
            environment=environment,
            client=client,
            body=body,
            idempotency_key=idempotency_key,
            environment_promotion_attempt_id=environment_promotion_attempt_id,
            environment_promotion_request_hash=environment_promotion_request_hash,
        )
    ).parsed
