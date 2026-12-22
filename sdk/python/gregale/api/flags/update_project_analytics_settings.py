from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.analytics_settings import AnalyticsSettings
from ...models.problem import Problem
from ...models.update_analytics_settings_request import UpdateAnalyticsSettingsRequest
from ...types import Response


def _get_kwargs(
    slug: str,
    environment: str,
    *,
    body: UpdateAnalyticsSettingsRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "patch",
        "url": "/v1/projects/{slug}/environments/{environment}/insights/settings".format(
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
) -> AnalyticsSettings | Problem | None:
    if response.status_code == 200:
        response_200 = AnalyticsSettings.from_dict(response.json())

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
) -> Response[AnalyticsSettings | Problem]:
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
    body: UpdateAnalyticsSettingsRequest,
) -> Response[AnalyticsSettings | Problem]:
    """Change the environment's analytics settings.

     request_events turns each request the environment's apps serve to a verified customer into a
    gregale.request event (route, method and status properties; latency as the value), from that moment
    on. Request events count toward the monthly event quota.

    Args:
        slug (str):
        environment (str):
        body (UpdateAnalyticsSettingsRequest): Changes an environment's analytics settings; an
            omitted field keeps its value.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AnalyticsSettings | Problem]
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
    body: UpdateAnalyticsSettingsRequest,
) -> AnalyticsSettings | Problem | None:
    """Change the environment's analytics settings.

     request_events turns each request the environment's apps serve to a verified customer into a
    gregale.request event (route, method and status properties; latency as the value), from that moment
    on. Request events count toward the monthly event quota.

    Args:
        slug (str):
        environment (str):
        body (UpdateAnalyticsSettingsRequest): Changes an environment's analytics settings; an
            omitted field keeps its value.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AnalyticsSettings | Problem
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
    body: UpdateAnalyticsSettingsRequest,
) -> Response[AnalyticsSettings | Problem]:
    """Change the environment's analytics settings.

     request_events turns each request the environment's apps serve to a verified customer into a
    gregale.request event (route, method and status properties; latency as the value), from that moment
    on. Request events count toward the monthly event quota.

    Args:
        slug (str):
        environment (str):
        body (UpdateAnalyticsSettingsRequest): Changes an environment's analytics settings; an
            omitted field keeps its value.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AnalyticsSettings | Problem]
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
    body: UpdateAnalyticsSettingsRequest,
) -> AnalyticsSettings | Problem | None:
    """Change the environment's analytics settings.

     request_events turns each request the environment's apps serve to a verified customer into a
    gregale.request event (route, method and status properties; latency as the value), from that moment
    on. Request events count toward the monthly event quota.

    Args:
        slug (str):
        environment (str):
        body (UpdateAnalyticsSettingsRequest): Changes an environment's analytics settings; an
            omitted field keeps its value.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AnalyticsSettings | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            environment=environment,
            client=client,
            body=body,
        )
    ).parsed
