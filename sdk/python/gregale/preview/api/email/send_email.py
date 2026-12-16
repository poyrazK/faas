from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.email_message import EmailMessage
from ...models.problem import Problem
from ...models.send_email_request import SendEmailRequest
from ...types import UNSET, Response, Unset


def _get_kwargs(
    *,
    body: SendEmailRequest,
    idempotency_key: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    if not isinstance(idempotency_key, Unset):
        headers["Idempotency-Key"] = idempotency_key

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/email/messages",
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> EmailMessage | Problem | None:
    if response.status_code == 202:
        response_202 = EmailMessage.from_dict(response.json())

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

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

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
) -> Response[EmailMessage | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
    body: SendEmailRequest,
    idempotency_key: str | Unset = UNSET,
) -> Response[EmailMessage | Problem]:
    """Send one message.

     Admits one message to up to 10 recipients from an address on a
    verified domain. Each recipient is one email against the plan's
    monthly allowance. Send the same Idempotency-Key when retrying.
    Refusals: 403 email_paused, email_held or email_test_recipient; 429
    email_allowance_reached, email_daily_ramp, email_test_limit or
    email_rate_limited.

    Args:
        idempotency_key (str | Unset):
        body (SendEmailRequest): One message. Text and HTML together are at most 256 KiB.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EmailMessage | Problem]
    """

    kwargs = _get_kwargs(
        body=body,
        idempotency_key=idempotency_key,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
    body: SendEmailRequest,
    idempotency_key: str | Unset = UNSET,
) -> EmailMessage | Problem | None:
    """Send one message.

     Admits one message to up to 10 recipients from an address on a
    verified domain. Each recipient is one email against the plan's
    monthly allowance. Send the same Idempotency-Key when retrying.
    Refusals: 403 email_paused, email_held or email_test_recipient; 429
    email_allowance_reached, email_daily_ramp, email_test_limit or
    email_rate_limited.

    Args:
        idempotency_key (str | Unset):
        body (SendEmailRequest): One message. Text and HTML together are at most 256 KiB.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EmailMessage | Problem
    """

    return sync_detailed(
        client=client,
        body=body,
        idempotency_key=idempotency_key,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    body: SendEmailRequest,
    idempotency_key: str | Unset = UNSET,
) -> Response[EmailMessage | Problem]:
    """Send one message.

     Admits one message to up to 10 recipients from an address on a
    verified domain. Each recipient is one email against the plan's
    monthly allowance. Send the same Idempotency-Key when retrying.
    Refusals: 403 email_paused, email_held or email_test_recipient; 429
    email_allowance_reached, email_daily_ramp, email_test_limit or
    email_rate_limited.

    Args:
        idempotency_key (str | Unset):
        body (SendEmailRequest): One message. Text and HTML together are at most 256 KiB.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EmailMessage | Problem]
    """

    kwargs = _get_kwargs(
        body=body,
        idempotency_key=idempotency_key,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    body: SendEmailRequest,
    idempotency_key: str | Unset = UNSET,
) -> EmailMessage | Problem | None:
    """Send one message.

     Admits one message to up to 10 recipients from an address on a
    verified domain. Each recipient is one email against the plan's
    monthly allowance. Send the same Idempotency-Key when retrying.
    Refusals: 403 email_paused, email_held or email_test_recipient; 429
    email_allowance_reached, email_daily_ramp, email_test_limit or
    email_rate_limited.

    Args:
        idempotency_key (str | Unset):
        body (SendEmailRequest): One message. Text and HTML together are at most 256 KiB.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EmailMessage | Problem
    """

    return (
        await asyncio_detailed(
            client=client,
            body=body,
            idempotency_key=idempotency_key,
        )
    ).parsed
