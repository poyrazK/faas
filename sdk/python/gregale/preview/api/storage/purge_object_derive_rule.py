from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ...client import AuthenticatedClient, Client
from ...models.object_derive_purge_request import ObjectDerivePurgeRequest
from ...models.object_derive_purge_result import ObjectDerivePurgeResult
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    bucket: UUID,
    rule: str,
    *,
    body: ObjectDerivePurgeRequest | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/buckets/{bucket}/derive-rules/{rule}/purge".format(
            slug=quote(str(slug), safe=""),
            bucket=quote(str(bucket), safe=""),
            rule=quote(str(rule), safe=""),
        ),
    }

    if not isinstance(body, Unset):
        _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ObjectDerivePurgeResult | Problem:
    if response.status_code == 200:
        response_200 = ObjectDerivePurgeResult.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ObjectDerivePurgeResult | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    bucket: UUID,
    rule: str,
    *,
    client: AuthenticatedClient | Client,
    body: ObjectDerivePurgeRequest | Unset = UNSET,
) -> Response[ObjectDerivePurgeResult | Problem]:
    """Delete the objects a derive rule rendered

     Preview (object-storage-derive). Finds, in key order, the keys the rule's renders still own from
    their write receipts, up to 100 per call (truncated and next say more remain; pass next as after);
    each is deleted only while the object there still has the ETag the render stored, otherwise it is
    kept and counted in skipped. source limits it to objects rendered from one source key; dry_run lists
    without deleting. Requires the bucket write grant.

    Args:
        slug (str):
        bucket (UUID):
        rule (str):
        body (ObjectDerivePurgeRequest | Unset): Which of a rule's rendered objects to delete, one
            page at a time.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ObjectDerivePurgeResult | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        bucket=bucket,
        rule=rule,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    bucket: UUID,
    rule: str,
    *,
    client: AuthenticatedClient | Client,
    body: ObjectDerivePurgeRequest | Unset = UNSET,
) -> ObjectDerivePurgeResult | Problem | None:
    """Delete the objects a derive rule rendered

     Preview (object-storage-derive). Finds, in key order, the keys the rule's renders still own from
    their write receipts, up to 100 per call (truncated and next say more remain; pass next as after);
    each is deleted only while the object there still has the ETag the render stored, otherwise it is
    kept and counted in skipped. source limits it to objects rendered from one source key; dry_run lists
    without deleting. Requires the bucket write grant.

    Args:
        slug (str):
        bucket (UUID):
        rule (str):
        body (ObjectDerivePurgeRequest | Unset): Which of a rule's rendered objects to delete, one
            page at a time.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ObjectDerivePurgeResult | Problem
    """

    return sync_detailed(
        slug=slug,
        bucket=bucket,
        rule=rule,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    bucket: UUID,
    rule: str,
    *,
    client: AuthenticatedClient | Client,
    body: ObjectDerivePurgeRequest | Unset = UNSET,
) -> Response[ObjectDerivePurgeResult | Problem]:
    """Delete the objects a derive rule rendered

     Preview (object-storage-derive). Finds, in key order, the keys the rule's renders still own from
    their write receipts, up to 100 per call (truncated and next say more remain; pass next as after);
    each is deleted only while the object there still has the ETag the render stored, otherwise it is
    kept and counted in skipped. source limits it to objects rendered from one source key; dry_run lists
    without deleting. Requires the bucket write grant.

    Args:
        slug (str):
        bucket (UUID):
        rule (str):
        body (ObjectDerivePurgeRequest | Unset): Which of a rule's rendered objects to delete, one
            page at a time.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ObjectDerivePurgeResult | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        bucket=bucket,
        rule=rule,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    bucket: UUID,
    rule: str,
    *,
    client: AuthenticatedClient | Client,
    body: ObjectDerivePurgeRequest | Unset = UNSET,
) -> ObjectDerivePurgeResult | Problem | None:
    """Delete the objects a derive rule rendered

     Preview (object-storage-derive). Finds, in key order, the keys the rule's renders still own from
    their write receipts, up to 100 per call (truncated and next say more remain; pass next as after);
    each is deleted only while the object there still has the ETag the render stored, otherwise it is
    kept and counted in skipped. source limits it to objects rendered from one source key; dry_run lists
    without deleting. Requires the bucket write grant.

    Args:
        slug (str):
        bucket (UUID):
        rule (str):
        body (ObjectDerivePurgeRequest | Unset): Which of a rule's rendered objects to delete, one
            page at a time.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ObjectDerivePurgeResult | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            bucket=bucket,
            rule=rule,
            client=client,
            body=body,
        )
    ).parsed
