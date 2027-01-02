from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.insight_import_batch_request import InsightImportBatchRequest
from ...models.insight_import_batch_result import InsightImportBatchResult
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    environment: str,
    id: UUID,
    *,
    body: InsightImportBatchRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/projects/{slug}/environments/{environment}/insights/imports/{id}/batches".format(
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            id=quote(str(id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> InsightImportBatchResult | Problem | None:
    if response.status_code == 200:
        response_200 = InsightImportBatchResult.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 402:
        response_402 = Problem.from_dict(response.json())

        return response_402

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
) -> Response[InsightImportBatchResult | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    environment: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: InsightImportBatchRequest,
) -> Response[InsightImportBatchResult | Problem]:
    """Add a batch of past events to an import.

     Batches are numbered from 0 and stored in order: a batch the import already holds adds nothing
    (replayed), and one past next_batch is 409 analytics_import_out_of_order. Events outside the
    import's range or that POST /v1/events would refuse are dropped as invalid. An event whose customer
    the account does not have is kept under its subject, and dropped as unknown_customer without one. A
    batch that does not fit this month's import allowance is refused whole with 402
    analytics_import_quota_exceeded. Imported events count in reports only, never in experiments,
    cohorts or export destinations.

    Args:
        slug (str):
        environment (str):
        id (UUID):
        body (InsightImportBatchRequest): One numbered batch of an import's events.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[InsightImportBatchResult | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        id=id,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    environment: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: InsightImportBatchRequest,
) -> InsightImportBatchResult | Problem | None:
    """Add a batch of past events to an import.

     Batches are numbered from 0 and stored in order: a batch the import already holds adds nothing
    (replayed), and one past next_batch is 409 analytics_import_out_of_order. Events outside the
    import's range or that POST /v1/events would refuse are dropped as invalid. An event whose customer
    the account does not have is kept under its subject, and dropped as unknown_customer without one. A
    batch that does not fit this month's import allowance is refused whole with 402
    analytics_import_quota_exceeded. Imported events count in reports only, never in experiments,
    cohorts or export destinations.

    Args:
        slug (str):
        environment (str):
        id (UUID):
        body (InsightImportBatchRequest): One numbered batch of an import's events.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        InsightImportBatchResult | Problem
    """

    return sync_detailed(
        slug=slug,
        environment=environment,
        id=id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    environment: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: InsightImportBatchRequest,
) -> Response[InsightImportBatchResult | Problem]:
    """Add a batch of past events to an import.

     Batches are numbered from 0 and stored in order: a batch the import already holds adds nothing
    (replayed), and one past next_batch is 409 analytics_import_out_of_order. Events outside the
    import's range or that POST /v1/events would refuse are dropped as invalid. An event whose customer
    the account does not have is kept under its subject, and dropped as unknown_customer without one. A
    batch that does not fit this month's import allowance is refused whole with 402
    analytics_import_quota_exceeded. Imported events count in reports only, never in experiments,
    cohorts or export destinations.

    Args:
        slug (str):
        environment (str):
        id (UUID):
        body (InsightImportBatchRequest): One numbered batch of an import's events.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[InsightImportBatchResult | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        id=id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    environment: str,
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: InsightImportBatchRequest,
) -> InsightImportBatchResult | Problem | None:
    """Add a batch of past events to an import.

     Batches are numbered from 0 and stored in order: a batch the import already holds adds nothing
    (replayed), and one past next_batch is 409 analytics_import_out_of_order. Events outside the
    import's range or that POST /v1/events would refuse are dropped as invalid. An event whose customer
    the account does not have is kept under its subject, and dropped as unknown_customer without one. A
    batch that does not fit this month's import allowance is refused whole with 402
    analytics_import_quota_exceeded. Imported events count in reports only, never in experiments,
    cohorts or export destinations.

    Args:
        slug (str):
        environment (str):
        id (UUID):
        body (InsightImportBatchRequest): One numbered batch of an import's events.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        InsightImportBatchResult | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            environment=environment,
            id=id,
            client=client,
            body=body,
        )
    ).parsed
