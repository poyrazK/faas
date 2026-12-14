from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ...client import AuthenticatedClient, Client
from ...models.object_download_part_batch import ObjectDownloadPartBatch
from ...models.object_download_part_batch_request import ObjectDownloadPartBatchRequest
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    bucket: UUID,
    *,
    body: ObjectDownloadPartBatchRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/buckets/{bucket}/download-plan/parts".format(
            slug=quote(str(slug), safe=""),
            bucket=quote(str(bucket), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ObjectDownloadPartBatch | Problem:
    if response.status_code == 200:
        response_200 = ObjectDownloadPartBatch.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ObjectDownloadPartBatch | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    bucket: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ObjectDownloadPartBatchRequest,
) -> Response[ObjectDownloadPartBatch | Problem]:
    """Sign a batch of verified download parts

     Requires storage:read or admin and a matching bucket grant. Provide
    the plan's ETag for the current object or its public immutable version
    ID. All proofs must match the selected revision and their part numbers.
    Each URL admits one stream. If fewer slots are available than parts
    requested, the response contains the issued prefix in request order.
    After downloading those parts, request the unissued parts.
    If the plan advertises batch recovery, reuse the same private
    recovery token and request body after a lost response. Recovery
    returns the original unclaimed URLs within their original lifetime.

    Args:
        slug (str):
        bucket (UUID):
        body (ObjectDownloadPartBatchRequest): Requests single-use URLs for a batch of parts from
            one verified plan.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ObjectDownloadPartBatch | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        bucket=bucket,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    bucket: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ObjectDownloadPartBatchRequest,
) -> ObjectDownloadPartBatch | Problem | None:
    """Sign a batch of verified download parts

     Requires storage:read or admin and a matching bucket grant. Provide
    the plan's ETag for the current object or its public immutable version
    ID. All proofs must match the selected revision and their part numbers.
    Each URL admits one stream. If fewer slots are available than parts
    requested, the response contains the issued prefix in request order.
    After downloading those parts, request the unissued parts.
    If the plan advertises batch recovery, reuse the same private
    recovery token and request body after a lost response. Recovery
    returns the original unclaimed URLs within their original lifetime.

    Args:
        slug (str):
        bucket (UUID):
        body (ObjectDownloadPartBatchRequest): Requests single-use URLs for a batch of parts from
            one verified plan.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ObjectDownloadPartBatch | Problem
    """

    return sync_detailed(
        slug=slug,
        bucket=bucket,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    bucket: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ObjectDownloadPartBatchRequest,
) -> Response[ObjectDownloadPartBatch | Problem]:
    """Sign a batch of verified download parts

     Requires storage:read or admin and a matching bucket grant. Provide
    the plan's ETag for the current object or its public immutable version
    ID. All proofs must match the selected revision and their part numbers.
    Each URL admits one stream. If fewer slots are available than parts
    requested, the response contains the issued prefix in request order.
    After downloading those parts, request the unissued parts.
    If the plan advertises batch recovery, reuse the same private
    recovery token and request body after a lost response. Recovery
    returns the original unclaimed URLs within their original lifetime.

    Args:
        slug (str):
        bucket (UUID):
        body (ObjectDownloadPartBatchRequest): Requests single-use URLs for a batch of parts from
            one verified plan.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ObjectDownloadPartBatch | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        bucket=bucket,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    bucket: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ObjectDownloadPartBatchRequest,
) -> ObjectDownloadPartBatch | Problem | None:
    """Sign a batch of verified download parts

     Requires storage:read or admin and a matching bucket grant. Provide
    the plan's ETag for the current object or its public immutable version
    ID. All proofs must match the selected revision and their part numbers.
    Each URL admits one stream. If fewer slots are available than parts
    requested, the response contains the issued prefix in request order.
    After downloading those parts, request the unissued parts.
    If the plan advertises batch recovery, reuse the same private
    recovery token and request body after a lost response. Recovery
    returns the original unclaimed URLs within their original lifetime.

    Args:
        slug (str):
        bucket (UUID):
        body (ObjectDownloadPartBatchRequest): Requests single-use URLs for a batch of parts from
            one verified plan.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ObjectDownloadPartBatch | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            bucket=bucket,
            client=client,
            body=body,
        )
    ).parsed
