from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ...client import AuthenticatedClient, Client
from ...models.object_sync_checksum import ObjectSyncChecksum
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    bucket: UUID,
    *,
    key: str,
    version_id: UUID | Unset = UNSET,
    if_match: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    if not isinstance(if_match, Unset):
        headers["If-Match"] = if_match

    params: dict[str, Any] = {}

    params["key"] = key

    json_version_id: str | Unset = UNSET
    if not isinstance(version_id, Unset):
        json_version_id = str(version_id)
    params["version_id"] = json_version_id

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/buckets/{bucket}/objects/checksum".format(
            slug=quote(str(slug), safe=""),
            bucket=quote(str(bucket), safe=""),
        ),
        "params": params,
    }

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> ObjectSyncChecksum | Problem:
    if response.status_code == 200:
        response_200 = ObjectSyncChecksum.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ObjectSyncChecksum | Problem]:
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
    key: str,
    version_id: UUID | Unset = UNSET,
    if_match: str | Unset = UNSET,
) -> Response[ObjectSyncChecksum | Problem]:
    """Read checksum metadata for a sync plan

     Fetches the SHA-256 or multipart checksum layout for an exact current ETag or an owned immutable
    version. Supply exactly one of If-Match and version_id. Requires the bucket read grant. Each
    provider metadata request is metered.

    Args:
        slug (str):
        bucket (UUID):
        key (str):
        version_id (UUID | Unset):
        if_match (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ObjectSyncChecksum | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        bucket=bucket,
        key=key,
        version_id=version_id,
        if_match=if_match,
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
    key: str,
    version_id: UUID | Unset = UNSET,
    if_match: str | Unset = UNSET,
) -> ObjectSyncChecksum | Problem | None:
    """Read checksum metadata for a sync plan

     Fetches the SHA-256 or multipart checksum layout for an exact current ETag or an owned immutable
    version. Supply exactly one of If-Match and version_id. Requires the bucket read grant. Each
    provider metadata request is metered.

    Args:
        slug (str):
        bucket (UUID):
        key (str):
        version_id (UUID | Unset):
        if_match (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ObjectSyncChecksum | Problem
    """

    return sync_detailed(
        slug=slug,
        bucket=bucket,
        client=client,
        key=key,
        version_id=version_id,
        if_match=if_match,
    ).parsed


async def asyncio_detailed(
    slug: str,
    bucket: UUID,
    *,
    client: AuthenticatedClient | Client,
    key: str,
    version_id: UUID | Unset = UNSET,
    if_match: str | Unset = UNSET,
) -> Response[ObjectSyncChecksum | Problem]:
    """Read checksum metadata for a sync plan

     Fetches the SHA-256 or multipart checksum layout for an exact current ETag or an owned immutable
    version. Supply exactly one of If-Match and version_id. Requires the bucket read grant. Each
    provider metadata request is metered.

    Args:
        slug (str):
        bucket (UUID):
        key (str):
        version_id (UUID | Unset):
        if_match (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ObjectSyncChecksum | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        bucket=bucket,
        key=key,
        version_id=version_id,
        if_match=if_match,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    bucket: UUID,
    *,
    client: AuthenticatedClient | Client,
    key: str,
    version_id: UUID | Unset = UNSET,
    if_match: str | Unset = UNSET,
) -> ObjectSyncChecksum | Problem | None:
    """Read checksum metadata for a sync plan

     Fetches the SHA-256 or multipart checksum layout for an exact current ETag or an owned immutable
    version. Supply exactly one of If-Match and version_id. Requires the bucket read grant. Each
    provider metadata request is metered.

    Args:
        slug (str):
        bucket (UUID):
        key (str):
        version_id (UUID | Unset):
        if_match (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ObjectSyncChecksum | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            bucket=bucket,
            client=client,
            key=key,
            version_id=version_id,
            if_match=if_match,
        )
    ).parsed
