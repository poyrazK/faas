from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.promotion_serving_verification import PromotionServingVerification
from ...models.regression_rollback_verification_request import RegressionRollbackVerificationRequest
from ...types import Response


def _get_kwargs(
    slug: str,
    operation: UUID,
    *,
    body: RegressionRollbackVerificationRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/rollbacks/{operation}/verify".format(
            slug=quote(str(slug), safe=""),
            operation=quote(str(operation), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | PromotionServingVerification | None:
    if response.status_code == 200:
        response_200 = PromotionServingVerification.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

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
) -> Response[Problem | PromotionServingVerification]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    operation: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: RegressionRollbackVerificationRequest,
) -> Response[Problem | PromotionServingVerification]:
    """Verify the restored release on the recorded regression route.

     Requires deploy and debugger access. The incident must match the exact
    completed rollback and identify a literal GET route of a public HTTP app.
    Observes that route at the canonical production URL and attributes the
    result to the restored release. The check can wake the restored release.

    Args:
        slug (str):
        operation (UUID):
        body (RegressionRollbackVerificationRequest): Choose the route to verify after restoring
            the reviewed production release.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | PromotionServingVerification]
    """

    kwargs = _get_kwargs(
        slug=slug,
        operation=operation,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    operation: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: RegressionRollbackVerificationRequest,
) -> Problem | PromotionServingVerification | None:
    """Verify the restored release on the recorded regression route.

     Requires deploy and debugger access. The incident must match the exact
    completed rollback and identify a literal GET route of a public HTTP app.
    Observes that route at the canonical production URL and attributes the
    result to the restored release. The check can wake the restored release.

    Args:
        slug (str):
        operation (UUID):
        body (RegressionRollbackVerificationRequest): Choose the route to verify after restoring
            the reviewed production release.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | PromotionServingVerification
    """

    return sync_detailed(
        slug=slug,
        operation=operation,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    operation: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: RegressionRollbackVerificationRequest,
) -> Response[Problem | PromotionServingVerification]:
    """Verify the restored release on the recorded regression route.

     Requires deploy and debugger access. The incident must match the exact
    completed rollback and identify a literal GET route of a public HTTP app.
    Observes that route at the canonical production URL and attributes the
    result to the restored release. The check can wake the restored release.

    Args:
        slug (str):
        operation (UUID):
        body (RegressionRollbackVerificationRequest): Choose the route to verify after restoring
            the reviewed production release.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | PromotionServingVerification]
    """

    kwargs = _get_kwargs(
        slug=slug,
        operation=operation,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    operation: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: RegressionRollbackVerificationRequest,
) -> Problem | PromotionServingVerification | None:
    """Verify the restored release on the recorded regression route.

     Requires deploy and debugger access. The incident must match the exact
    completed rollback and identify a literal GET route of a public HTTP app.
    Observes that route at the canonical production URL and attributes the
    result to the restored release. The check can wake the restored release.

    Args:
        slug (str):
        operation (UUID):
        body (RegressionRollbackVerificationRequest): Choose the route to verify after restoring
            the reviewed production release.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | PromotionServingVerification
    """

    return (
        await asyncio_detailed(
            slug=slug,
            operation=operation,
            client=client,
            body=body,
        )
    ).parsed
