from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.insight_import import InsightImport
from ...models.problem import Problem
from ...models.start_insight_import_request import StartInsightImportRequest
from ...types import Response


def _get_kwargs(
    slug: str,
    environment: str,
    *,
    body: StartInsightImportRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/projects/{slug}/environments/{environment}/insights/imports".format(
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
) -> InsightImport | Problem | None:
    if response.status_code == 200:
        response_200 = InsightImport.from_dict(response.json())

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

    if response.status_code == 422:
        response_422 = Problem.from_dict(response.json())

        return response_422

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
) -> Response[InsightImport | Problem]:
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
    body: StartInsightImportRequest,
) -> Response[InsightImport | Problem]:
    """Start an event history import, or continue one.

     The fingerprint identifies the imported files. Starting the same fingerprint and settings again
    returns the import that exists, and its next_batch says where to go on; the same fingerprint with
    other settings is 409 analytics_import_exists. The range is fixed when the import starts: from is no
    earlier than the plan's retention, at most 90 days ago, and until no later than now. An environment
    lists at most 100 imports (409 analytics_import_limit).

    Args:
        slug (str):
        environment (str):
        body (StartInsightImportRequest): Starts an event history import.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[InsightImport | Problem]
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
    body: StartInsightImportRequest,
) -> InsightImport | Problem | None:
    """Start an event history import, or continue one.

     The fingerprint identifies the imported files. Starting the same fingerprint and settings again
    returns the import that exists, and its next_batch says where to go on; the same fingerprint with
    other settings is 409 analytics_import_exists. The range is fixed when the import starts: from is no
    earlier than the plan's retention, at most 90 days ago, and until no later than now. An environment
    lists at most 100 imports (409 analytics_import_limit).

    Args:
        slug (str):
        environment (str):
        body (StartInsightImportRequest): Starts an event history import.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        InsightImport | Problem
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
    body: StartInsightImportRequest,
) -> Response[InsightImport | Problem]:
    """Start an event history import, or continue one.

     The fingerprint identifies the imported files. Starting the same fingerprint and settings again
    returns the import that exists, and its next_batch says where to go on; the same fingerprint with
    other settings is 409 analytics_import_exists. The range is fixed when the import starts: from is no
    earlier than the plan's retention, at most 90 days ago, and until no later than now. An environment
    lists at most 100 imports (409 analytics_import_limit).

    Args:
        slug (str):
        environment (str):
        body (StartInsightImportRequest): Starts an event history import.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[InsightImport | Problem]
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
    body: StartInsightImportRequest,
) -> InsightImport | Problem | None:
    """Start an event history import, or continue one.

     The fingerprint identifies the imported files. Starting the same fingerprint and settings again
    returns the import that exists, and its next_batch says where to go on; the same fingerprint with
    other settings is 409 analytics_import_exists. The range is fixed when the import starts: from is no
    earlier than the plan's retention, at most 90 days ago, and until no later than now. An environment
    lists at most 100 imports (409 analytics_import_limit).

    Args:
        slug (str):
        environment (str):
        body (StartInsightImportRequest): Starts an event history import.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        InsightImport | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            environment=environment,
            client=client,
            body=body,
        )
    ).parsed
