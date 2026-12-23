from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.insight_event_path_accounts_page import InsightEventPathAccountsPage
from ...models.insight_event_path_accounts_request import InsightEventPathAccountsRequest
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    *,
    body: InsightEventPathAccountsRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/paths/accounts".format(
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
) -> InsightEventPathAccountsPage | Problem | None:
    if response.status_code == 200:
        response_200 = InsightEventPathAccountsPage.from_dict(response.json())

        return response_200

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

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
) -> Response[InsightEventPathAccountsPage | Problem]:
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
    body: InsightEventPathAccountsRequest,
) -> Response[InsightEventPathAccountsPage | Problem]:
    """List the accounts in an event path branch in a company project.

     Use the effective query window returned with the event paths. Counts cover all matching accounts
    across pages (POST /insights/paths/accounts in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        body (InsightEventPathAccountsRequest): Insight event path accounts request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[InsightEventPathAccountsPage | Problem]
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
    body: InsightEventPathAccountsRequest,
) -> InsightEventPathAccountsPage | Problem | None:
    """List the accounts in an event path branch in a company project.

     Use the effective query window returned with the event paths. Counts cover all matching accounts
    across pages (POST /insights/paths/accounts in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        body (InsightEventPathAccountsRequest): Insight event path accounts request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        InsightEventPathAccountsPage | Problem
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
    body: InsightEventPathAccountsRequest,
) -> Response[InsightEventPathAccountsPage | Problem]:
    """List the accounts in an event path branch in a company project.

     Use the effective query window returned with the event paths. Counts cover all matching accounts
    across pages (POST /insights/paths/accounts in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        body (InsightEventPathAccountsRequest): Insight event path accounts request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[InsightEventPathAccountsPage | Problem]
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
    body: InsightEventPathAccountsRequest,
) -> InsightEventPathAccountsPage | Problem | None:
    """List the accounts in an event path branch in a company project.

     Use the effective query window returned with the event paths. Counts cover all matching accounts
    across pages (POST /insights/paths/accounts in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        body (InsightEventPathAccountsRequest): Insight event path accounts request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        InsightEventPathAccountsPage | Problem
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
