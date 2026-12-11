from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ...client import AuthenticatedClient, Client
from ...models.list_object_lifecycle_deletions_outcome import (
    ListObjectLifecycleDeletionsOutcome,
)
from ...models.object_lifecycle_deletion_list import ObjectLifecycleDeletionList
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    bucket: UUID,
    scan: UUID,
    *,
    prefix: str | Unset = UNSET,
    outcome: ListObjectLifecycleDeletionsOutcome | Unset = UNSET,
    limit: int | Unset = 10,
    cursor: UUID | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["prefix"] = prefix

    json_outcome: str | Unset = UNSET
    if not isinstance(outcome, Unset):
        json_outcome = outcome

    params["outcome"] = json_outcome

    params["limit"] = limit

    json_cursor: str | Unset = UNSET
    if not isinstance(cursor, Unset):
        json_cursor = str(cursor)
    params["cursor"] = json_cursor

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/buckets/{bucket}/lifecycle/scans/{scan}/deletions".format(
            slug=quote(str(slug), safe=""),
            bucket=quote(str(bucket), safe=""),
            scan=quote(str(scan), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ObjectLifecycleDeletionList | Problem:
    if response.status_code == 200:
        response_200 = ObjectLifecycleDeletionList.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ObjectLifecycleDeletionList | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    bucket: UUID,
    scan: UUID,
    *,
    client: AuthenticatedClient | Client,
    prefix: str | Unset = UNSET,
    outcome: ListObjectLifecycleDeletionsOutcome | Unset = UNSET,
    limit: int | Unset = 10,
    cursor: UUID | Unset = UNSET,
) -> Response[ObjectLifecycleDeletionList | Problem]:
    """List recorded object and version deletions for a lifecycle scan

     Requires storage manage scope and both bucket read and write grants. Returns retained receipts in
    object key and receipt ID order without contacting the storage provider. Available while ingress is
    disabled.

    Args:
        slug (str):
        bucket (UUID):
        scan (UUID):
        prefix (str | Unset):
        outcome (ListObjectLifecycleDeletionsOutcome | Unset):
        limit (int | Unset):  Default: 10.
        cursor (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ObjectLifecycleDeletionList | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        bucket=bucket,
        scan=scan,
        prefix=prefix,
        outcome=outcome,
        limit=limit,
        cursor=cursor,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    bucket: UUID,
    scan: UUID,
    *,
    client: AuthenticatedClient | Client,
    prefix: str | Unset = UNSET,
    outcome: ListObjectLifecycleDeletionsOutcome | Unset = UNSET,
    limit: int | Unset = 10,
    cursor: UUID | Unset = UNSET,
) -> ObjectLifecycleDeletionList | Problem | None:
    """List recorded object and version deletions for a lifecycle scan

     Requires storage manage scope and both bucket read and write grants. Returns retained receipts in
    object key and receipt ID order without contacting the storage provider. Available while ingress is
    disabled.

    Args:
        slug (str):
        bucket (UUID):
        scan (UUID):
        prefix (str | Unset):
        outcome (ListObjectLifecycleDeletionsOutcome | Unset):
        limit (int | Unset):  Default: 10.
        cursor (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ObjectLifecycleDeletionList | Problem
    """

    return sync_detailed(
        slug=slug,
        bucket=bucket,
        scan=scan,
        client=client,
        prefix=prefix,
        outcome=outcome,
        limit=limit,
        cursor=cursor,
    ).parsed


async def asyncio_detailed(
    slug: str,
    bucket: UUID,
    scan: UUID,
    *,
    client: AuthenticatedClient | Client,
    prefix: str | Unset = UNSET,
    outcome: ListObjectLifecycleDeletionsOutcome | Unset = UNSET,
    limit: int | Unset = 10,
    cursor: UUID | Unset = UNSET,
) -> Response[ObjectLifecycleDeletionList | Problem]:
    """List recorded object and version deletions for a lifecycle scan

     Requires storage manage scope and both bucket read and write grants. Returns retained receipts in
    object key and receipt ID order without contacting the storage provider. Available while ingress is
    disabled.

    Args:
        slug (str):
        bucket (UUID):
        scan (UUID):
        prefix (str | Unset):
        outcome (ListObjectLifecycleDeletionsOutcome | Unset):
        limit (int | Unset):  Default: 10.
        cursor (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ObjectLifecycleDeletionList | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        bucket=bucket,
        scan=scan,
        prefix=prefix,
        outcome=outcome,
        limit=limit,
        cursor=cursor,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    bucket: UUID,
    scan: UUID,
    *,
    client: AuthenticatedClient | Client,
    prefix: str | Unset = UNSET,
    outcome: ListObjectLifecycleDeletionsOutcome | Unset = UNSET,
    limit: int | Unset = 10,
    cursor: UUID | Unset = UNSET,
) -> ObjectLifecycleDeletionList | Problem | None:
    """List recorded object and version deletions for a lifecycle scan

     Requires storage manage scope and both bucket read and write grants. Returns retained receipts in
    object key and receipt ID order without contacting the storage provider. Available while ingress is
    disabled.

    Args:
        slug (str):
        bucket (UUID):
        scan (UUID):
        prefix (str | Unset):
        outcome (ListObjectLifecycleDeletionsOutcome | Unset):
        limit (int | Unset):  Default: 10.
        cursor (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ObjectLifecycleDeletionList | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            bucket=bucket,
            scan=scan,
            client=client,
            prefix=prefix,
            outcome=outcome,
            limit=limit,
            cursor=cursor,
        )
    ).parsed
