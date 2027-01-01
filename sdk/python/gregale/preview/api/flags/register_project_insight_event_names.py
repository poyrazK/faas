from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.insight_event_names_registered import InsightEventNamesRegistered
from ...models.problem import Problem
from ...models.register_insight_event_names_request import RegisterInsightEventNamesRequest
from ...types import Response


def _get_kwargs(
    slug: str,
    environment: str,
    *,
    body: RegisterInsightEventNamesRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/projects/{slug}/environments/{environment}/insights/event-names".format(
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
) -> InsightEventNamesRegistered | Problem | None:
    if response.status_code == 200:
        response_200 = InsightEventNamesRegistered.from_dict(response.json())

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
) -> Response[InsightEventNamesRegistered | Problem]:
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
    body: RegisterInsightEventNamesRequest,
) -> Response[InsightEventNamesRegistered | Problem]:
    """Register event names and property keys before their first event.

     An event of a visitor who has not signed up can only use registered names and keys. An event that
    names a customer registers its own; this registers them without one. All or nothing: 409
    analytics_event_name_limit or analytics_property_key_limit registers none. Registering a known name
    changes nothing. Requires product analytics on a plan that keeps analytics.

    Args:
        slug (str):
        environment (str):
        body (RegisterInsightEventNamesRequest): Event names and property keys to register; at
            least one of either.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[InsightEventNamesRegistered | Problem]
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
    body: RegisterInsightEventNamesRequest,
) -> InsightEventNamesRegistered | Problem | None:
    """Register event names and property keys before their first event.

     An event of a visitor who has not signed up can only use registered names and keys. An event that
    names a customer registers its own; this registers them without one. All or nothing: 409
    analytics_event_name_limit or analytics_property_key_limit registers none. Registering a known name
    changes nothing. Requires product analytics on a plan that keeps analytics.

    Args:
        slug (str):
        environment (str):
        body (RegisterInsightEventNamesRequest): Event names and property keys to register; at
            least one of either.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        InsightEventNamesRegistered | Problem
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
    body: RegisterInsightEventNamesRequest,
) -> Response[InsightEventNamesRegistered | Problem]:
    """Register event names and property keys before their first event.

     An event of a visitor who has not signed up can only use registered names and keys. An event that
    names a customer registers its own; this registers them without one. All or nothing: 409
    analytics_event_name_limit or analytics_property_key_limit registers none. Registering a known name
    changes nothing. Requires product analytics on a plan that keeps analytics.

    Args:
        slug (str):
        environment (str):
        body (RegisterInsightEventNamesRequest): Event names and property keys to register; at
            least one of either.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[InsightEventNamesRegistered | Problem]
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
    body: RegisterInsightEventNamesRequest,
) -> InsightEventNamesRegistered | Problem | None:
    """Register event names and property keys before their first event.

     An event of a visitor who has not signed up can only use registered names and keys. An event that
    names a customer registers its own; this registers them without one. All or nothing: 409
    analytics_event_name_limit or analytics_property_key_limit registers none. Registering a known name
    changes nothing. Requires product analytics on a plan that keeps analytics.

    Args:
        slug (str):
        environment (str):
        body (RegisterInsightEventNamesRequest): Event names and property keys to register; at
            least one of either.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        InsightEventNamesRegistered | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            environment=environment,
            client=client,
            body=body,
        )
    ).parsed
