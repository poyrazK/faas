from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ...client import AuthenticatedClient, Client
from ...models.object_download_part_batch_release import ObjectDownloadPartBatchRelease
from ...models.object_download_part_batch_release_request import ObjectDownloadPartBatchReleaseRequest
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    bucket: UUID,
    *,
    body: ObjectDownloadPartBatchReleaseRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/buckets/{bucket}/download-plan/parts/release".format(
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
) -> ObjectDownloadPartBatchRelease | Problem:
    if response.status_code == 200:
        response_200 = ObjectDownloadPartBatchRelease.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ObjectDownloadPartBatchRelease | Problem]:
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
    body: ObjectDownloadPartBatchReleaseRequest,
) -> Response[ObjectDownloadPartBatchRelease | Problem]:
    """Release unused download URLs from a batch

     Requires the authenticated caller and bucket used to sign the batch.
    Releases unclaimed URLs identified by the private recovery token.
    Claimed streams can finish. A release also prevents a pending signing
    request for the token from reserving grants. Repeating the call returns
    zero newly released grants.

    Args:
        slug (str):
        bucket (UUID):
        body (ObjectDownloadPartBatchReleaseRequest): Identifies a signing attempt whose unclaimed
            part grants should be released.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ObjectDownloadPartBatchRelease | Problem]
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
    body: ObjectDownloadPartBatchReleaseRequest,
) -> ObjectDownloadPartBatchRelease | Problem | None:
    """Release unused download URLs from a batch

     Requires the authenticated caller and bucket used to sign the batch.
    Releases unclaimed URLs identified by the private recovery token.
    Claimed streams can finish. A release also prevents a pending signing
    request for the token from reserving grants. Repeating the call returns
    zero newly released grants.

    Args:
        slug (str):
        bucket (UUID):
        body (ObjectDownloadPartBatchReleaseRequest): Identifies a signing attempt whose unclaimed
            part grants should be released.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ObjectDownloadPartBatchRelease | Problem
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
    body: ObjectDownloadPartBatchReleaseRequest,
) -> Response[ObjectDownloadPartBatchRelease | Problem]:
    """Release unused download URLs from a batch

     Requires the authenticated caller and bucket used to sign the batch.
    Releases unclaimed URLs identified by the private recovery token.
    Claimed streams can finish. A release also prevents a pending signing
    request for the token from reserving grants. Repeating the call returns
    zero newly released grants.

    Args:
        slug (str):
        bucket (UUID):
        body (ObjectDownloadPartBatchReleaseRequest): Identifies a signing attempt whose unclaimed
            part grants should be released.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ObjectDownloadPartBatchRelease | Problem]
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
    body: ObjectDownloadPartBatchReleaseRequest,
) -> ObjectDownloadPartBatchRelease | Problem | None:
    """Release unused download URLs from a batch

     Requires the authenticated caller and bucket used to sign the batch.
    Releases unclaimed URLs identified by the private recovery token.
    Claimed streams can finish. A release also prevents a pending signing
    request for the token from reserving grants. Repeating the call returns
    zero newly released grants.

    Args:
        slug (str):
        bucket (UUID):
        body (ObjectDownloadPartBatchReleaseRequest): Identifies a signing attempt whose unclaimed
            part grants should be released.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ObjectDownloadPartBatchRelease | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            bucket=bucket,
            client=client,
            body=body,
        )
    ).parsed
