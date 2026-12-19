import datetime
from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.insight_account_activity_page import InsightAccountActivityPage
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    customer: UUID,
    *,
    from_: datetime.datetime,
    until: datetime.datetime,
    event: str | Unset = UNSET,
    cursor: str | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_from_ = from_.isoformat()
    params["from"] = json_from_

    json_until = until.isoformat()
    params["until"] = json_until

    params["event"] = event

    params["cursor"] = cursor

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/accounts/{customer}/activity".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            customer=quote(str(customer), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> InsightAccountActivityPage | Problem | None:
    if response.status_code == 200:
        response_200 = InsightAccountActivityPage.from_dict(response.json())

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
) -> Response[InsightAccountActivityPage | Problem]:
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
    customer: UUID,
    *,
    client: AuthenticatedClient | Client,
    from_: datetime.datetime,
    until: datetime.datetime,
    event: str | Unset = UNSET,
    cursor: str | Unset = UNSET,
) -> Response[InsightAccountActivityPage | Problem]:
    """List tracked product events for one customer account in a company project.

     Returns up to 50 events, newest first, within a range clipped to available raw history. Use the
    cursor with the same account, range and event filter to load older events (GET
    /insights/accounts/{customer}/activity in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        customer (UUID):
        from_ (datetime.datetime):
        until (datetime.datetime):
        event (str | Unset):
        cursor (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[InsightAccountActivityPage | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        customer=customer,
        from_=from_,
        until=until,
        event=event,
        cursor=cursor,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    environment: str,
    customer: UUID,
    *,
    client: AuthenticatedClient | Client,
    from_: datetime.datetime,
    until: datetime.datetime,
    event: str | Unset = UNSET,
    cursor: str | Unset = UNSET,
) -> InsightAccountActivityPage | Problem | None:
    """List tracked product events for one customer account in a company project.

     Returns up to 50 events, newest first, within a range clipped to available raw history. Use the
    cursor with the same account, range and event filter to load older events (GET
    /insights/accounts/{customer}/activity in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        customer (UUID):
        from_ (datetime.datetime):
        until (datetime.datetime):
        event (str | Unset):
        cursor (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        InsightAccountActivityPage | Problem
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        customer=customer,
        client=client,
        from_=from_,
        until=until,
        event=event,
        cursor=cursor,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    customer: UUID,
    *,
    client: AuthenticatedClient | Client,
    from_: datetime.datetime,
    until: datetime.datetime,
    event: str | Unset = UNSET,
    cursor: str | Unset = UNSET,
) -> Response[InsightAccountActivityPage | Problem]:
    """List tracked product events for one customer account in a company project.

     Returns up to 50 events, newest first, within a range clipped to available raw history. Use the
    cursor with the same account, range and event filter to load older events (GET
    /insights/accounts/{customer}/activity in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        customer (UUID):
        from_ (datetime.datetime):
        until (datetime.datetime):
        event (str | Unset):
        cursor (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[InsightAccountActivityPage | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        customer=customer,
        from_=from_,
        until=until,
        event=event,
        cursor=cursor,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    customer: UUID,
    *,
    client: AuthenticatedClient | Client,
    from_: datetime.datetime,
    until: datetime.datetime,
    event: str | Unset = UNSET,
    cursor: str | Unset = UNSET,
) -> InsightAccountActivityPage | Problem | None:
    """List tracked product events for one customer account in a company project.

     Returns up to 50 events, newest first, within a range clipped to available raw history. Use the
    cursor with the same account, range and event filter to load older events (GET
    /insights/accounts/{customer}/activity in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        customer (UUID):
        from_ (datetime.datetime):
        until (datetime.datetime):
        event (str | Unset):
        cursor (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        InsightAccountActivityPage | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            customer=customer,
            client=client,
            from_=from_,
            until=until,
            event=event,
            cursor=cursor,
        )
    ).parsed
