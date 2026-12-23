from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.receive_secret_sync_webhook_body import ReceiveSecretSyncWebhookBody
from ...models.receive_secret_sync_webhook_response_202 import ReceiveSecretSyncWebhookResponse202
from ...types import UNSET, Response, Unset


def _get_kwargs(
    id: UUID,
    *,
    body: ReceiveSecretSyncWebhookBody | Unset = UNSET,
    x_doppler_signature: str,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    headers["X-Doppler-Signature"] = x_doppler_signature

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/secret-syncs/{id}/webhook".format(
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
) -> Problem | ReceiveSecretSyncWebhookResponse202 | None:
    if response.status_code == 202:
        response_202 = ReceiveSecretSyncWebhookResponse202.from_dict(response.json())

        return response_202

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 413:
        response_413 = Problem.from_dict(response.json())

        return response_413

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ReceiveSecretSyncWebhookResponse202]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReceiveSecretSyncWebhookBody | Unset = UNSET,
    x_doppler_signature: str,
) -> Response[Problem | ReceiveSecretSyncWebhookResponse202]:
    """Doppler's change notification for a secret sync.

     This route does not use a Gregale bearer key. X-Doppler-Signature
    must be sha256= and the hex HMAC-SHA256 of the raw body under the
    sync's webhook secret. A verified call only marks the sync due; the
    next run reads the config through Doppler's API, and the body is
    never read for values. An unknown sync and a bad signature both
    answer 401; failures count against a per-IP limit.

    Args:
        id (UUID):
        x_doppler_signature (str):
        body (ReceiveSecretSyncWebhookBody | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReceiveSecretSyncWebhookResponse202]
    """

    kwargs = _get_kwargs(
        id=id,
        body=body,
        x_doppler_signature=x_doppler_signature,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReceiveSecretSyncWebhookBody | Unset = UNSET,
    x_doppler_signature: str,
) -> Problem | ReceiveSecretSyncWebhookResponse202 | None:
    """Doppler's change notification for a secret sync.

     This route does not use a Gregale bearer key. X-Doppler-Signature
    must be sha256= and the hex HMAC-SHA256 of the raw body under the
    sync's webhook secret. A verified call only marks the sync due; the
    next run reads the config through Doppler's API, and the body is
    never read for values. An unknown sync and a bad signature both
    answer 401; failures count against a per-IP limit.

    Args:
        id (UUID):
        x_doppler_signature (str):
        body (ReceiveSecretSyncWebhookBody | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReceiveSecretSyncWebhookResponse202
    """

    return sync_detailed(
        id=id,
        client=client,
        body=body,
        x_doppler_signature=x_doppler_signature,
    ).parsed


async def asyncio_detailed(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReceiveSecretSyncWebhookBody | Unset = UNSET,
    x_doppler_signature: str,
) -> Response[Problem | ReceiveSecretSyncWebhookResponse202]:
    """Doppler's change notification for a secret sync.

     This route does not use a Gregale bearer key. X-Doppler-Signature
    must be sha256= and the hex HMAC-SHA256 of the raw body under the
    sync's webhook secret. A verified call only marks the sync due; the
    next run reads the config through Doppler's API, and the body is
    never read for values. An unknown sync and a bad signature both
    answer 401; failures count against a per-IP limit.

    Args:
        id (UUID):
        x_doppler_signature (str):
        body (ReceiveSecretSyncWebhookBody | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReceiveSecretSyncWebhookResponse202]
    """

    kwargs = _get_kwargs(
        id=id,
        body=body,
        x_doppler_signature=x_doppler_signature,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReceiveSecretSyncWebhookBody | Unset = UNSET,
    x_doppler_signature: str,
) -> Problem | ReceiveSecretSyncWebhookResponse202 | None:
    """Doppler's change notification for a secret sync.

     This route does not use a Gregale bearer key. X-Doppler-Signature
    must be sha256= and the hex HMAC-SHA256 of the raw body under the
    sync's webhook secret. A verified call only marks the sync due; the
    next run reads the config through Doppler's API, and the body is
    never read for values. An unknown sync and a bad signature both
    answer 401; failures count against a per-IP limit.

    Args:
        id (UUID):
        x_doppler_signature (str):
        body (ReceiveSecretSyncWebhookBody | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReceiveSecretSyncWebhookResponse202
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
            body=body,
            x_doppler_signature=x_doppler_signature,
        )
    ).parsed
