from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.send_email_batch_request import SendEmailBatchRequest
from ...models.send_email_batch_response import SendEmailBatchResponse
from ...types import Response


def _get_kwargs(
    *,
    body: SendEmailBatchRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/email/batch",
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | SendEmailBatchResponse | None:
    if response.status_code == 200:
        response_200 = SendEmailBatchResponse.from_dict(response.json())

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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | SendEmailBatchResponse]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
    body: SendEmailBatchRequest,
) -> Response[Problem | SendEmailBatchResponse]:
    """Send up to 100 messages.

     Admits each message in order and reports each outcome; a refused
    message does not stop the rest. Every message carries its own
    idempotency_key, so retrying the whole batch sends nothing twice. At
    most 100 messages and 4 MiB.

    Args:
        body (SendEmailBatchRequest): Up to 100 messages sent in one request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SendEmailBatchResponse]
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
    client: AuthenticatedClient | Client,
    body: SendEmailBatchRequest,
) -> Problem | SendEmailBatchResponse | None:
    """Send up to 100 messages.

     Admits each message in order and reports each outcome; a refused
    message does not stop the rest. Every message carries its own
    idempotency_key, so retrying the whole batch sends nothing twice. At
    most 100 messages and 4 MiB.

    Args:
        body (SendEmailBatchRequest): Up to 100 messages sent in one request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SendEmailBatchResponse
    """

    return sync_detailed(
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    body: SendEmailBatchRequest,
) -> Response[Problem | SendEmailBatchResponse]:
    """Send up to 100 messages.

     Admits each message in order and reports each outcome; a refused
    message does not stop the rest. Every message carries its own
    idempotency_key, so retrying the whole batch sends nothing twice. At
    most 100 messages and 4 MiB.

    Args:
        body (SendEmailBatchRequest): Up to 100 messages sent in one request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SendEmailBatchResponse]
    """

    kwargs = _get_kwargs(
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    body: SendEmailBatchRequest,
) -> Problem | SendEmailBatchResponse | None:
    """Send up to 100 messages.

     Admits each message in order and reports each outcome; a refused
    message does not stop the rest. Every message carries its own
    idempotency_key, so retrying the whole batch sends nothing twice. At
    most 100 messages and 4 MiB.

    Args:
        body (SendEmailBatchRequest): Up to 100 messages sent in one request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SendEmailBatchResponse
    """

    return (
        await asyncio_detailed(
            client=client,
            body=body,
        )
    ).parsed
