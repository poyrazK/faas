from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.data_api_change_webhook_test_request import DataAPIChangeWebhookTestRequest
from ...models.deliver_app_event_response import DeliverAppEventResponse
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    id: str,
    *,
    body: DataAPIChangeWebhookTestRequest | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/webhooks/{id}/data-change-test".format(
            slug=quote(str(slug), safe=""),
            id=quote(str(id), safe=""),
        ),
    }

    if not isinstance(body, Unset):
        _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> DeliverAppEventResponse | Problem | None:
    if response.status_code == 202:
        response_202 = DeliverAppEventResponse.from_dict(response.json())

        return response_202

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 402:
        response_402 = Problem.from_dict(response.json())

        return response_402

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[DeliverAppEventResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: DataAPIChangeWebhookTestRequest | Unset = UNSET,
) -> Response[DeliverAppEventResponse | Problem]:
    r"""Send a sample Data API change to a webhook.

     Queues a data_api.change delivery describing a sample change that
    one of the webhook's data_change rules matches (ADR-20261130140000).
    It is signed, retried and logged like a real delivery and its
    payload carries \"test\": true. Table and op default to the first
    rule and its first operation.

    Args:
        slug (str):
        id (str):
        body (DataAPIChangeWebhookTestRequest | Unset): Which rule a test delivery samples
            (ADR-20261130140000); both default to the webhook's first rule and its first operation.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DeliverAppEventResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        id=id,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: DataAPIChangeWebhookTestRequest | Unset = UNSET,
) -> DeliverAppEventResponse | Problem | None:
    r"""Send a sample Data API change to a webhook.

     Queues a data_api.change delivery describing a sample change that
    one of the webhook's data_change rules matches (ADR-20261130140000).
    It is signed, retried and logged like a real delivery and its
    payload carries \"test\": true. Table and op default to the first
    rule and its first operation.

    Args:
        slug (str):
        id (str):
        body (DataAPIChangeWebhookTestRequest | Unset): Which rule a test delivery samples
            (ADR-20261130140000); both default to the webhook's first rule and its first operation.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DeliverAppEventResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        id=id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: DataAPIChangeWebhookTestRequest | Unset = UNSET,
) -> Response[DeliverAppEventResponse | Problem]:
    r"""Send a sample Data API change to a webhook.

     Queues a data_api.change delivery describing a sample change that
    one of the webhook's data_change rules matches (ADR-20261130140000).
    It is signed, retried and logged like a real delivery and its
    payload carries \"test\": true. Table and op default to the first
    rule and its first operation.

    Args:
        slug (str):
        id (str):
        body (DataAPIChangeWebhookTestRequest | Unset): Which rule a test delivery samples
            (ADR-20261130140000); both default to the webhook's first rule and its first operation.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DeliverAppEventResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        id=id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: DataAPIChangeWebhookTestRequest | Unset = UNSET,
) -> DeliverAppEventResponse | Problem | None:
    r"""Send a sample Data API change to a webhook.

     Queues a data_api.change delivery describing a sample change that
    one of the webhook's data_change rules matches (ADR-20261130140000).
    It is signed, retried and logged like a real delivery and its
    payload carries \"test\": true. Table and op default to the first
    rule and its first operation.

    Args:
        slug (str):
        id (str):
        body (DataAPIChangeWebhookTestRequest | Unset): Which rule a test delivery samples
            (ADR-20261130140000); both default to the webhook's first rule and its first operation.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DeliverAppEventResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            id=id,
            client=client,
            body=body,
        )
    ).parsed
