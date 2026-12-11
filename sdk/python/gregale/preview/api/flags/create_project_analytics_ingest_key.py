from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.analytics_ingest_key import AnalyticsIngestKey
from ...models.create_analytics_ingest_key_request import CreateAnalyticsIngestKeyRequest
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    environment: str,
    *,
    body: CreateAnalyticsIngestKeyRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/projects/{slug}/environments/{environment}/insights/keys".format(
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
) -> AnalyticsIngestKey | Problem | None:
    if response.status_code == 201:
        response_201 = AnalyticsIngestKey.from_dict(response.json())

        return response_201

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
) -> Response[AnalyticsIngestKey | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateAnalyticsIngestKeyRequest,
) -> Response[AnalyticsIngestKey | Problem]:
    """Create an analytics ingest key.

     A server key (gik_s_) is a secret for POST /v1/events from any backend. A browser key (gik_p_) is
    publishable: analytics events only, from 1 to 10 allowed https origins (http only for localhost).
    The key is returned once. At most 10 active keys per environment (409 analytics_ingest_key_limit).

    Args:
        slug (str):
        environment (str):
        body (CreateAnalyticsIngestKeyRequest): Creates an analytics ingest key.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AnalyticsIngestKey | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateAnalyticsIngestKeyRequest,
) -> AnalyticsIngestKey | Problem | None:
    """Create an analytics ingest key.

     A server key (gik_s_) is a secret for POST /v1/events from any backend. A browser key (gik_p_) is
    publishable: analytics events only, from 1 to 10 allowed https origins (http only for localhost).
    The key is returned once. At most 10 active keys per environment (409 analytics_ingest_key_limit).

    Args:
        slug (str):
        environment (str):
        body (CreateAnalyticsIngestKeyRequest): Creates an analytics ingest key.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AnalyticsIngestKey | Problem
    """

    return sync_detailed(
        slug=slug,
        environment=environment,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateAnalyticsIngestKeyRequest,
) -> Response[AnalyticsIngestKey | Problem]:
    """Create an analytics ingest key.

     A server key (gik_s_) is a secret for POST /v1/events from any backend. A browser key (gik_p_) is
    publishable: analytics events only, from 1 to 10 allowed https origins (http only for localhost).
    The key is returned once. At most 10 active keys per environment (409 analytics_ingest_key_limit).

    Args:
        slug (str):
        environment (str):
        body (CreateAnalyticsIngestKeyRequest): Creates an analytics ingest key.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AnalyticsIngestKey | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateAnalyticsIngestKeyRequest,
) -> AnalyticsIngestKey | Problem | None:
    """Create an analytics ingest key.

     A server key (gik_s_) is a secret for POST /v1/events from any backend. A browser key (gik_p_) is
    publishable: analytics events only, from 1 to 10 allowed https origins (http only for localhost).
    The key is returned once. At most 10 active keys per environment (409 analytics_ingest_key_limit).

    Args:
        slug (str):
        environment (str):
        body (CreateAnalyticsIngestKeyRequest): Creates an analytics ingest key.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AnalyticsIngestKey | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            environment=environment,
            client=client,
            body=body,
        )
    ).parsed
