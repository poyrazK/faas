from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ...client import AuthenticatedClient, Client
from ...models.object_download_plan import ObjectDownloadPlan
from ...models.object_download_plan_request import ObjectDownloadPlanRequest
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    bucket: UUID,
    *,
    body: ObjectDownloadPlanRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/buckets/{bucket}/download-plan".format(
            slug=quote(str(slug), safe=""),
            bucket=quote(str(bucket), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> ObjectDownloadPlan | Problem:
    if response.status_code == 200:
        response_200 = ObjectDownloadPlan.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ObjectDownloadPlan | Problem]:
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
    body: ObjectDownloadPlanRequest,
) -> Response[ObjectDownloadPlan | Problem]:
    """Plan a verified parallel multipart download

     Requires storage:read or admin and a matching bucket grant. Fetches
    the verified layout for the current object or an immutable version.
    Use the part proofs with the batch signing endpoint or with individual
    authenticated signed-url requests. The response grants no direct access
    to object bytes. Part proofs expire after ten minutes.

    Args:
        slug (str):
        bucket (UUID):
        body (ObjectDownloadPlanRequest): Selects the object revision to inspect for a verified
            multipart download.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ObjectDownloadPlan | Problem]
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
    body: ObjectDownloadPlanRequest,
) -> ObjectDownloadPlan | Problem | None:
    """Plan a verified parallel multipart download

     Requires storage:read or admin and a matching bucket grant. Fetches
    the verified layout for the current object or an immutable version.
    Use the part proofs with the batch signing endpoint or with individual
    authenticated signed-url requests. The response grants no direct access
    to object bytes. Part proofs expire after ten minutes.

    Args:
        slug (str):
        bucket (UUID):
        body (ObjectDownloadPlanRequest): Selects the object revision to inspect for a verified
            multipart download.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ObjectDownloadPlan | Problem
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
    body: ObjectDownloadPlanRequest,
) -> Response[ObjectDownloadPlan | Problem]:
    """Plan a verified parallel multipart download

     Requires storage:read or admin and a matching bucket grant. Fetches
    the verified layout for the current object or an immutable version.
    Use the part proofs with the batch signing endpoint or with individual
    authenticated signed-url requests. The response grants no direct access
    to object bytes. Part proofs expire after ten minutes.

    Args:
        slug (str):
        bucket (UUID):
        body (ObjectDownloadPlanRequest): Selects the object revision to inspect for a verified
            multipart download.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ObjectDownloadPlan | Problem]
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
    body: ObjectDownloadPlanRequest,
) -> ObjectDownloadPlan | Problem | None:
    """Plan a verified parallel multipart download

     Requires storage:read or admin and a matching bucket grant. Fetches
    the verified layout for the current object or an immutable version.
    Use the part proofs with the batch signing endpoint or with individual
    authenticated signed-url requests. The response grants no direct access
    to object bytes. Part proofs expire after ten minutes.

    Args:
        slug (str):
        bucket (UUID):
        body (ObjectDownloadPlanRequest): Selects the object revision to inspect for a verified
            multipart download.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ObjectDownloadPlan | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            bucket=bucket,
            client=client,
            body=body,
        )
    ).parsed
