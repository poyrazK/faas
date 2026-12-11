from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ...client import AuthenticatedClient, Client
from ...models.object_derive_rules import ObjectDeriveRules
from ...models.object_derive_rules_request import ObjectDeriveRulesRequest
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    bucket: UUID,
    *,
    body: ObjectDeriveRulesRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/apps/{slug}/buckets/{bucket}/derive-rules".format(
            slug=quote(str(slug), safe=""),
            bucket=quote(str(bucket), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> ObjectDeriveRules | Problem:
    if response.status_code == 200:
        response_200 = ObjectDeriveRules.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ObjectDeriveRules | Problem]:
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
    body: ObjectDeriveRulesRequest,
) -> Response[ObjectDeriveRules | Problem]:
    """Replace the derive rules one owner set

     Preview (object-storage-derive), Hobby and higher. Replaces the rules set by managed_by (api, the
    default, or manifest) and keeps the other owner's; a name the other owner holds answers 409
    object_derive_rule_owned. Rules exist only on public buckets (409
    object_derive_requires_public_bucket); a bucket holds up to 20.

    Args:
        slug (str):
        bucket (UUID):
        body (ObjectDeriveRulesRequest): The rules one owner sets on a bucket, replacing that
            owner's previous rules.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ObjectDeriveRules | Problem]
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
    body: ObjectDeriveRulesRequest,
) -> ObjectDeriveRules | Problem | None:
    """Replace the derive rules one owner set

     Preview (object-storage-derive), Hobby and higher. Replaces the rules set by managed_by (api, the
    default, or manifest) and keeps the other owner's; a name the other owner holds answers 409
    object_derive_rule_owned. Rules exist only on public buckets (409
    object_derive_requires_public_bucket); a bucket holds up to 20.

    Args:
        slug (str):
        bucket (UUID):
        body (ObjectDeriveRulesRequest): The rules one owner sets on a bucket, replacing that
            owner's previous rules.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ObjectDeriveRules | Problem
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
    body: ObjectDeriveRulesRequest,
) -> Response[ObjectDeriveRules | Problem]:
    """Replace the derive rules one owner set

     Preview (object-storage-derive), Hobby and higher. Replaces the rules set by managed_by (api, the
    default, or manifest) and keeps the other owner's; a name the other owner holds answers 409
    object_derive_rule_owned. Rules exist only on public buckets (409
    object_derive_requires_public_bucket); a bucket holds up to 20.

    Args:
        slug (str):
        bucket (UUID):
        body (ObjectDeriveRulesRequest): The rules one owner sets on a bucket, replacing that
            owner's previous rules.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ObjectDeriveRules | Problem]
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
    body: ObjectDeriveRulesRequest,
) -> ObjectDeriveRules | Problem | None:
    """Replace the derive rules one owner set

     Preview (object-storage-derive), Hobby and higher. Replaces the rules set by managed_by (api, the
    default, or manifest) and keeps the other owner's; a name the other owner holds answers 409
    object_derive_rule_owned. Rules exist only on public buckets (409
    object_derive_requires_public_bucket); a bucket holds up to 20.

    Args:
        slug (str):
        bucket (UUID):
        body (ObjectDeriveRulesRequest): The rules one owner sets on a bucket, replacing that
            owner's previous rules.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ObjectDeriveRules | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            bucket=bucket,
            client=client,
            body=body,
        )
    ).parsed
