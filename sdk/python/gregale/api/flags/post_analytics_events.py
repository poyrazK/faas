from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.flag_events_response import FlagEventsResponse
from ...models.ingest_events_request import IngestEventsRequest
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    *,
    body: IngestEventsRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/events",
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> FlagEventsResponse | Problem | None:
    if response.status_code == 200:
        response_200 = FlagEventsResponse.from_dict(response.json())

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

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[FlagEventsResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient,
    body: IngestEventsRequest,
) -> Response[FlagEventsResponse | Problem]:
    """Send analytics events with an ingest key.

     Events from any backend (server key) or a browser (browser key, from its allowed origins). Each
    event names its customer by customer_id or customer_ref (the platform tenant's external reference);
    unknown customers are dropped. With a browser key an event that carries a subject may name no
    customer, where anonymous visitors are enabled; it counts in subject insights only. Names starting
    gregale. are reserved and counted invalid. A server key sent with an Origin header is refused.
    Accepted events count against the monthly event quota; browser events never feed experiments or
    cohorts. Each key sends at most 20 batches a second.

    Args:
        body (IngestEventsRequest): A batch of events sent with an ingest key.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[FlagEventsResponse | Problem]
    """

    kwargs = _get_kwargs(
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient,
    body: IngestEventsRequest,
) -> FlagEventsResponse | Problem | None:
    """Send analytics events with an ingest key.

     Events from any backend (server key) or a browser (browser key, from its allowed origins). Each
    event names its customer by customer_id or customer_ref (the platform tenant's external reference);
    unknown customers are dropped. With a browser key an event that carries a subject may name no
    customer, where anonymous visitors are enabled; it counts in subject insights only. Names starting
    gregale. are reserved and counted invalid. A server key sent with an Origin header is refused.
    Accepted events count against the monthly event quota; browser events never feed experiments or
    cohorts. Each key sends at most 20 batches a second.

    Args:
        body (IngestEventsRequest): A batch of events sent with an ingest key.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        FlagEventsResponse | Problem
    """

    return sync_detailed(
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient,
    body: IngestEventsRequest,
) -> Response[FlagEventsResponse | Problem]:
    """Send analytics events with an ingest key.

     Events from any backend (server key) or a browser (browser key, from its allowed origins). Each
    event names its customer by customer_id or customer_ref (the platform tenant's external reference);
    unknown customers are dropped. With a browser key an event that carries a subject may name no
    customer, where anonymous visitors are enabled; it counts in subject insights only. Names starting
    gregale. are reserved and counted invalid. A server key sent with an Origin header is refused.
    Accepted events count against the monthly event quota; browser events never feed experiments or
    cohorts. Each key sends at most 20 batches a second.

    Args:
        body (IngestEventsRequest): A batch of events sent with an ingest key.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[FlagEventsResponse | Problem]
    """

    kwargs = _get_kwargs(
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient,
    body: IngestEventsRequest,
) -> FlagEventsResponse | Problem | None:
    """Send analytics events with an ingest key.

     Events from any backend (server key) or a browser (browser key, from its allowed origins). Each
    event names its customer by customer_id or customer_ref (the platform tenant's external reference);
    unknown customers are dropped. With a browser key an event that carries a subject may name no
    customer, where anonymous visitors are enabled; it counts in subject insights only. Names starting
    gregale. are reserved and counted invalid. A server key sent with an Origin header is refused.
    Accepted events count against the monthly event quota; browser events never feed experiments or
    cohorts. Each key sends at most 20 batches a second.

    Args:
        body (IngestEventsRequest): A batch of events sent with an ingest key.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        FlagEventsResponse | Problem
    """

    return (
        await asyncio_detailed(
            client=client,
            body=body,
        )
    ).parsed
