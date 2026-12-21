from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ...client import AuthenticatedClient, Client
from ...models.batch_bucket_object_sync_head_tag_scope import (
    BatchBucketObjectSyncHeadTagScope,
)
from ...models.object_sync_head_batch import ObjectSyncHeadBatch
from ...models.object_sync_head_batch_request import ObjectSyncHeadBatchRequest
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    bucket: UUID,
    *,
    body: ObjectSyncHeadBatchRequest,
    tag_scope: BatchBucketObjectSyncHeadTagScope | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    params: dict[str, Any] = {}

    json_tag_scope: str | Unset = UNSET
    if not isinstance(tag_scope, Unset):
        json_tag_scope = tag_scope

    params["tag_scope"] = json_tag_scope

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/buckets/{bucket}/objects/sync-head".format(
            slug=quote(str(slug), safe=""),
            bucket=quote(str(bucket), safe=""),
        ),
        "params": params,
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> ObjectSyncHeadBatch | Problem:
    if response.status_code == 200:
        response_200 = ObjectSyncHeadBatch.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ObjectSyncHeadBatch | Problem]:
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
    body: ObjectSyncHeadBatchRequest,
    tag_scope: BatchBucketObjectSyncHeadTagScope | Unset = UNSET,
) -> Response[ObjectSyncHeadBatch | Problem]:
    """Read object metadata for restore preflight

     Reads the current object or exact immutable version for each selector in order. Requires the bucket
    read grant. Each provider HEAD and optional tag lookup is metered. Branch overlay buckets use the
    signed gateway HEAD path.

    Args:
        slug (str):
        bucket (UUID):
        tag_scope (BatchBucketObjectSyncHeadTagScope | Unset):
        body (ObjectSyncHeadBatchRequest): Object selectors to inspect during restore preflight.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ObjectSyncHeadBatch | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        bucket=bucket,
        body=body,
        tag_scope=tag_scope,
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
    body: ObjectSyncHeadBatchRequest,
    tag_scope: BatchBucketObjectSyncHeadTagScope | Unset = UNSET,
) -> ObjectSyncHeadBatch | Problem | None:
    """Read object metadata for restore preflight

     Reads the current object or exact immutable version for each selector in order. Requires the bucket
    read grant. Each provider HEAD and optional tag lookup is metered. Branch overlay buckets use the
    signed gateway HEAD path.

    Args:
        slug (str):
        bucket (UUID):
        tag_scope (BatchBucketObjectSyncHeadTagScope | Unset):
        body (ObjectSyncHeadBatchRequest): Object selectors to inspect during restore preflight.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ObjectSyncHeadBatch | Problem
    """

    return sync_detailed(
        slug=slug,
        bucket=bucket,
        client=client,
        body=body,
        tag_scope=tag_scope,
    ).parsed


async def asyncio_detailed(
    slug: str,
    bucket: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ObjectSyncHeadBatchRequest,
    tag_scope: BatchBucketObjectSyncHeadTagScope | Unset = UNSET,
) -> Response[ObjectSyncHeadBatch | Problem]:
    """Read object metadata for restore preflight

     Reads the current object or exact immutable version for each selector in order. Requires the bucket
    read grant. Each provider HEAD and optional tag lookup is metered. Branch overlay buckets use the
    signed gateway HEAD path.

    Args:
        slug (str):
        bucket (UUID):
        tag_scope (BatchBucketObjectSyncHeadTagScope | Unset):
        body (ObjectSyncHeadBatchRequest): Object selectors to inspect during restore preflight.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ObjectSyncHeadBatch | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        bucket=bucket,
        body=body,
        tag_scope=tag_scope,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    bucket: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ObjectSyncHeadBatchRequest,
    tag_scope: BatchBucketObjectSyncHeadTagScope | Unset = UNSET,
) -> ObjectSyncHeadBatch | Problem | None:
    """Read object metadata for restore preflight

     Reads the current object or exact immutable version for each selector in order. Requires the bucket
    read grant. Each provider HEAD and optional tag lookup is metered. Branch overlay buckets use the
    signed gateway HEAD path.

    Args:
        slug (str):
        bucket (UUID):
        tag_scope (BatchBucketObjectSyncHeadTagScope | Unset):
        body (ObjectSyncHeadBatchRequest): Object selectors to inspect during restore preflight.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ObjectSyncHeadBatch | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            bucket=bucket,
            client=client,
            body=body,
            tag_scope=tag_scope,
        )
    ).parsed
