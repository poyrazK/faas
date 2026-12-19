import datetime
from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.saved_insight import SavedInsight
from ...models.saved_insight_request import SavedInsightRequest
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    *,
    body: SavedInsightRequest,
    expected_updated_at: datetime.datetime | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    params: dict[str, Any] = {}

    json_expected_updated_at: str | Unset = UNSET
    if not isinstance(expected_updated_at, Unset):
        json_expected_updated_at = expected_updated_at.isoformat()
    params["expected_updated_at"] = json_expected_updated_at

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            key=quote(str(key), safe=""),
        ),
        "params": params,
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Problem | SavedInsight | None:
    if response.status_code == 200:
        response_200 = SavedInsight.from_dict(response.json())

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
) -> Response[Problem | SavedInsight]:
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
    key: str,
    *,
    client: AuthenticatedClient | Client,
    body: SavedInsightRequest,
    expected_updated_at: datetime.datetime | Unset = UNSET,
) -> Response[Problem | SavedInsight]:
    """Replace a saved insight in a company project.

     Replaces the query and schedule. Changing the query, range or alert resets the alert state to ok
    (PUT /insights/saved/{key} in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        expected_updated_at (datetime.datetime | Unset):
        body (SavedInsightRequest): A saved insight: exactly the query of its kind, without from
            or until, over the last range_days days. A digest or alert needs at least one notification
            channel.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SavedInsight]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        key=key,
        body=body,
        expected_updated_at=expected_updated_at,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    body: SavedInsightRequest,
    expected_updated_at: datetime.datetime | Unset = UNSET,
) -> Problem | SavedInsight | None:
    """Replace a saved insight in a company project.

     Replaces the query and schedule. Changing the query, range or alert resets the alert state to ok
    (PUT /insights/saved/{key} in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        expected_updated_at (datetime.datetime | Unset):
        body (SavedInsightRequest): A saved insight: exactly the query of its kind, without from
            or until, over the last range_days days. A digest or alert needs at least one notification
            channel.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SavedInsight
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        key=key,
        client=client,
        body=body,
        expected_updated_at=expected_updated_at,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    body: SavedInsightRequest,
    expected_updated_at: datetime.datetime | Unset = UNSET,
) -> Response[Problem | SavedInsight]:
    """Replace a saved insight in a company project.

     Replaces the query and schedule. Changing the query, range or alert resets the alert state to ok
    (PUT /insights/saved/{key} in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        expected_updated_at (datetime.datetime | Unset):
        body (SavedInsightRequest): A saved insight: exactly the query of its kind, without from
            or until, over the last range_days days. A digest or alert needs at least one notification
            channel.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SavedInsight]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        key=key,
        body=body,
        expected_updated_at=expected_updated_at,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    body: SavedInsightRequest,
    expected_updated_at: datetime.datetime | Unset = UNSET,
) -> Problem | SavedInsight | None:
    """Replace a saved insight in a company project.

     Replaces the query and schedule. Changing the query, range or alert resets the alert state to ok
    (PUT /insights/saved/{key} in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        expected_updated_at (datetime.datetime | Unset):
        body (SavedInsightRequest): A saved insight: exactly the query of its kind, without from
            or until, over the last range_days days. A digest or alert needs at least one notification
            channel.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SavedInsight
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            key=key,
            client=client,
            body=body,
            expected_updated_at=expected_updated_at,
        )
    ).parsed
