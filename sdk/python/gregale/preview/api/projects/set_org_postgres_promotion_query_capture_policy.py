from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.postgres_promotion_query_capture_policy import PostgresPromotionQueryCapturePolicy
from ...models.problem import Problem
from ...models.set_postgres_promotion_query_capture_policy_request import SetPostgresPromotionQueryCapturePolicyRequest
from ...types import Response


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    *,
    body: SetPostgresPromotionQueryCapturePolicyRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/postgres-query-capture".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PostgresPromotionQueryCapturePolicy | Problem | None:
    if response.status_code == 200:
        response_200 = PostgresPromotionQueryCapturePolicy.from_dict(response.json())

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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[PostgresPromotionQueryCapturePolicy | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    body: SetPostgresPromotionQueryCapturePolicyRequest,
) -> Response[PostgresPromotionQueryCapturePolicy | Problem]:
    """Select a PostgreSQL binding for comparisons after future promotions (organization scope).

     Requires project environment access and account-wide PostgreSQL management access. Query Insights
    must already be enabled for the selected binding's database (organization postgres query capture
    update).

    Args:
        organization (str):
        slug (str):
        environment (str):
        body (SetPostgresPromotionQueryCapturePolicyRequest): Choose which bound database to
            sample after promotion and configure its alert.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresPromotionQueryCapturePolicy | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    body: SetPostgresPromotionQueryCapturePolicyRequest,
) -> PostgresPromotionQueryCapturePolicy | Problem | None:
    """Select a PostgreSQL binding for comparisons after future promotions (organization scope).

     Requires project environment access and account-wide PostgreSQL management access. Query Insights
    must already be enabled for the selected binding's database (organization postgres query capture
    update).

    Args:
        organization (str):
        slug (str):
        environment (str):
        body (SetPostgresPromotionQueryCapturePolicyRequest): Choose which bound database to
            sample after promotion and configure its alert.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresPromotionQueryCapturePolicy | Problem
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    body: SetPostgresPromotionQueryCapturePolicyRequest,
) -> Response[PostgresPromotionQueryCapturePolicy | Problem]:
    """Select a PostgreSQL binding for comparisons after future promotions (organization scope).

     Requires project environment access and account-wide PostgreSQL management access. Query Insights
    must already be enabled for the selected binding's database (organization postgres query capture
    update).

    Args:
        organization (str):
        slug (str):
        environment (str):
        body (SetPostgresPromotionQueryCapturePolicyRequest): Choose which bound database to
            sample after promotion and configure its alert.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresPromotionQueryCapturePolicy | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    body: SetPostgresPromotionQueryCapturePolicyRequest,
) -> PostgresPromotionQueryCapturePolicy | Problem | None:
    """Select a PostgreSQL binding for comparisons after future promotions (organization scope).

     Requires project environment access and account-wide PostgreSQL management access. Query Insights
    must already be enabled for the selected binding's database (organization postgres query capture
    update).

    Args:
        organization (str):
        slug (str):
        environment (str):
        body (SetPostgresPromotionQueryCapturePolicyRequest): Choose which bound database to
            sample after promotion and configure its alert.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresPromotionQueryCapturePolicy | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            client=client,
            body=body,
        )
    ).parsed
