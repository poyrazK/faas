from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.list_email_messages_response import ListEmailMessagesResponse
from ...models.list_email_messages_status import ListEmailMessagesStatus
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    *,
    limit: int | Unset = UNSET,
    after: str | Unset = UNSET,
    status: ListEmailMessagesStatus | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["limit"] = limit

    params["after"] = after

    json_status: str | Unset = UNSET
    if not isinstance(status, Unset):
        json_status = status

    params["status"] = json_status

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/email/messages",
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ListEmailMessagesResponse | Problem | None:
    if response.status_code == 200:
        response_200 = ListEmailMessagesResponse.from_dict(response.json())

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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ListEmailMessagesResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
    limit: int | Unset = UNSET,
    after: str | Unset = UNSET,
    status: ListEmailMessagesStatus | Unset = UNSET,
) -> Response[ListEmailMessagesResponse | Problem]:
    """List messages newest first.

     The message log, newest first, with each recipient's delivery status.

    Args:
        limit (int | Unset):
        after (str | Unset):
        status (ListEmailMessagesStatus | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ListEmailMessagesResponse | Problem]
    """

    kwargs = _get_kwargs(
        limit=limit,
        after=after,
        status=status,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
    limit: int | Unset = UNSET,
    after: str | Unset = UNSET,
    status: ListEmailMessagesStatus | Unset = UNSET,
) -> ListEmailMessagesResponse | Problem | None:
    """List messages newest first.

     The message log, newest first, with each recipient's delivery status.

    Args:
        limit (int | Unset):
        after (str | Unset):
        status (ListEmailMessagesStatus | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ListEmailMessagesResponse | Problem
    """

    return sync_detailed(
        client=client,
        limit=limit,
        after=after,
        status=status,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    limit: int | Unset = UNSET,
    after: str | Unset = UNSET,
    status: ListEmailMessagesStatus | Unset = UNSET,
) -> Response[ListEmailMessagesResponse | Problem]:
    """List messages newest first.

     The message log, newest first, with each recipient's delivery status.

    Args:
        limit (int | Unset):
        after (str | Unset):
        status (ListEmailMessagesStatus | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ListEmailMessagesResponse | Problem]
    """

    kwargs = _get_kwargs(
        limit=limit,
        after=after,
        status=status,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    limit: int | Unset = UNSET,
    after: str | Unset = UNSET,
    status: ListEmailMessagesStatus | Unset = UNSET,
) -> ListEmailMessagesResponse | Problem | None:
    """List messages newest first.

     The message log, newest first, with each recipient's delivery status.

    Args:
        limit (int | Unset):
        after (str | Unset):
        status (ListEmailMessagesStatus | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ListEmailMessagesResponse | Problem
    """

    return (
        await asyncio_detailed(
            client=client,
            limit=limit,
            after=after,
            status=status,
        )
    ).parsed
