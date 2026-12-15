from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.outbound_ai_customer_limit import OutboundAICustomerLimit
from ...models.problem import Problem
from ...models.put_outbound_ai_customer_limit_request import PutOutboundAICustomerLimitRequest
from ...types import Response


def _get_kwargs(
    integration: UUID,
    customer: str,
    *,
    body: PutOutboundAICustomerLimitRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/outbound/integrations/{integration}/ai-customer-limits/{customer}".format(
            integration=quote(str(integration), safe=""),
            customer=quote(str(customer), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> OutboundAICustomerLimit | Problem | None:
    if response.status_code == 200:
        response_200 = OutboundAICustomerLimit.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 402:
        response_402 = Problem.from_dict(response.json())

        return response_402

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
) -> Response[OutboundAICustomerLimit | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    integration: UUID,
    customer: str,
    *,
    client: AuthenticatedClient | Client,
    body: PutOutboundAICustomerLimitRequest,
) -> Response[OutboundAICustomerLimit | Problem]:
    """Set one customer's own daily AI limits.

     Requires MFA and deploy-write scope and AI handling on the integration. A call that names the
    customer with X-Gregale-AI-Customer is refused with 429 outbound_ai_customer_limit, carrying limit,
    observed and docs_url, once the customer's settled UTC-day use reaches a limit, before the provider.
    An integration gives at most 1000 customers limits of their own; one more answers 409
    outbound_ai_customer_limits_full.

    Args:
        integration (UUID):
        customer (str):
        body (PutOutboundAICustomerLimitRequest): One customer's own UTC-day AI limits; at least
            one is required, and a null one keeps the integration's.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[OutboundAICustomerLimit | Problem]
    """

    kwargs = _get_kwargs(
        integration=integration,
        customer=customer,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    integration: UUID,
    customer: str,
    *,
    client: AuthenticatedClient | Client,
    body: PutOutboundAICustomerLimitRequest,
) -> OutboundAICustomerLimit | Problem | None:
    """Set one customer's own daily AI limits.

     Requires MFA and deploy-write scope and AI handling on the integration. A call that names the
    customer with X-Gregale-AI-Customer is refused with 429 outbound_ai_customer_limit, carrying limit,
    observed and docs_url, once the customer's settled UTC-day use reaches a limit, before the provider.
    An integration gives at most 1000 customers limits of their own; one more answers 409
    outbound_ai_customer_limits_full.

    Args:
        integration (UUID):
        customer (str):
        body (PutOutboundAICustomerLimitRequest): One customer's own UTC-day AI limits; at least
            one is required, and a null one keeps the integration's.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        OutboundAICustomerLimit | Problem
    """

    return sync_detailed(
        integration=integration,
        customer=customer,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    integration: UUID,
    customer: str,
    *,
    client: AuthenticatedClient | Client,
    body: PutOutboundAICustomerLimitRequest,
) -> Response[OutboundAICustomerLimit | Problem]:
    """Set one customer's own daily AI limits.

     Requires MFA and deploy-write scope and AI handling on the integration. A call that names the
    customer with X-Gregale-AI-Customer is refused with 429 outbound_ai_customer_limit, carrying limit,
    observed and docs_url, once the customer's settled UTC-day use reaches a limit, before the provider.
    An integration gives at most 1000 customers limits of their own; one more answers 409
    outbound_ai_customer_limits_full.

    Args:
        integration (UUID):
        customer (str):
        body (PutOutboundAICustomerLimitRequest): One customer's own UTC-day AI limits; at least
            one is required, and a null one keeps the integration's.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[OutboundAICustomerLimit | Problem]
    """

    kwargs = _get_kwargs(
        integration=integration,
        customer=customer,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    integration: UUID,
    customer: str,
    *,
    client: AuthenticatedClient | Client,
    body: PutOutboundAICustomerLimitRequest,
) -> OutboundAICustomerLimit | Problem | None:
    """Set one customer's own daily AI limits.

     Requires MFA and deploy-write scope and AI handling on the integration. A call that names the
    customer with X-Gregale-AI-Customer is refused with 429 outbound_ai_customer_limit, carrying limit,
    observed and docs_url, once the customer's settled UTC-day use reaches a limit, before the provider.
    An integration gives at most 1000 customers limits of their own; one more answers 409
    outbound_ai_customer_limits_full.

    Args:
        integration (UUID):
        customer (str):
        body (PutOutboundAICustomerLimitRequest): One customer's own UTC-day AI limits; at least
            one is required, and a null one keeps the integration's.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        OutboundAICustomerLimit | Problem
    """

    return (
        await asyncio_detailed(
            integration=integration,
            customer=customer,
            client=client,
            body=body,
        )
    ).parsed
