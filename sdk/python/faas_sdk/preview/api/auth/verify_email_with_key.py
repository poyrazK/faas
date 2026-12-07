from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.email_verification_confirm_request import EmailVerificationConfirmRequest
from ...models.email_verification_confirm_response import EmailVerificationConfirmResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    *,
    body: EmailVerificationConfirmRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/auth/verify-email/confirm",
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> EmailVerificationConfirmResponse | Problem | None:
    if response.status_code == 200:
        response_200 = EmailVerificationConfirmResponse.from_dict(response.json())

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

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 410:
        response_410 = Problem.from_dict(response.json())

        return response_410

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[EmailVerificationConfirmResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
    body: EmailVerificationConfirmRequest,
) -> Response[EmailVerificationConfirmResponse | Problem]:
    """Verify the email address with the token from the mailed link.

     The browser-free way to spend a verification link: send the `token`
    query value of the mailed link with the account's own full-access API
    key. The token proves the mailbox and the key proves the account, as
    a signed-in browser does on the link page. A token issued for another
    account is refused with `403` and is not spent, as is a link from
    another Gregale (`409`) when `link_host` is sent. Only these token
    refusals (`403`, `410`) count toward the per-IP limit shared with the
    sign-in routes. Available after the 30-day verification period ends,
    when other routes answer `email_verification_required`.

    Args:
        body (EmailVerificationConfirmRequest): Body of `POST /v1/auth/verify-email/confirm`.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EmailVerificationConfirmResponse | Problem]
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
    body: EmailVerificationConfirmRequest,
) -> EmailVerificationConfirmResponse | Problem | None:
    """Verify the email address with the token from the mailed link.

     The browser-free way to spend a verification link: send the `token`
    query value of the mailed link with the account's own full-access API
    key. The token proves the mailbox and the key proves the account, as
    a signed-in browser does on the link page. A token issued for another
    account is refused with `403` and is not spent, as is a link from
    another Gregale (`409`) when `link_host` is sent. Only these token
    refusals (`403`, `410`) count toward the per-IP limit shared with the
    sign-in routes. Available after the 30-day verification period ends,
    when other routes answer `email_verification_required`.

    Args:
        body (EmailVerificationConfirmRequest): Body of `POST /v1/auth/verify-email/confirm`.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EmailVerificationConfirmResponse | Problem
    """

    return sync_detailed(
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    body: EmailVerificationConfirmRequest,
) -> Response[EmailVerificationConfirmResponse | Problem]:
    """Verify the email address with the token from the mailed link.

     The browser-free way to spend a verification link: send the `token`
    query value of the mailed link with the account's own full-access API
    key. The token proves the mailbox and the key proves the account, as
    a signed-in browser does on the link page. A token issued for another
    account is refused with `403` and is not spent, as is a link from
    another Gregale (`409`) when `link_host` is sent. Only these token
    refusals (`403`, `410`) count toward the per-IP limit shared with the
    sign-in routes. Available after the 30-day verification period ends,
    when other routes answer `email_verification_required`.

    Args:
        body (EmailVerificationConfirmRequest): Body of `POST /v1/auth/verify-email/confirm`.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EmailVerificationConfirmResponse | Problem]
    """

    kwargs = _get_kwargs(
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    body: EmailVerificationConfirmRequest,
) -> EmailVerificationConfirmResponse | Problem | None:
    """Verify the email address with the token from the mailed link.

     The browser-free way to spend a verification link: send the `token`
    query value of the mailed link with the account's own full-access API
    key. The token proves the mailbox and the key proves the account, as
    a signed-in browser does on the link page. A token issued for another
    account is refused with `403` and is not spent, as is a link from
    another Gregale (`409`) when `link_host` is sent. Only these token
    refusals (`403`, `410`) count toward the per-IP limit shared with the
    sign-in routes. Available after the 30-day verification period ends,
    when other routes answer `email_verification_required`.

    Args:
        body (EmailVerificationConfirmRequest): Body of `POST /v1/auth/verify-email/confirm`.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EmailVerificationConfirmResponse | Problem
    """

    return (
        await asyncio_detailed(
            client=client,
            body=body,
        )
    ).parsed
