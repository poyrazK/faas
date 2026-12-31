from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.release_notes_delivery import ReleaseNotesDelivery
from ...models.set_release_notes_delivery_request import SetReleaseNotesDeliveryRequest
from ...types import Response


def _get_kwargs(
    slug: str,
    *,
    body: SetReleaseNotesDeliveryRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/apps/{slug}/release-notes-delivery".format(
            slug=quote(str(slug), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ReleaseNotesDelivery | None:
    if response.status_code == 200:
        response_200 = ReleaseNotesDelivery.from_dict(response.json())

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
) -> Response[Problem | ReleaseNotesDelivery]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: SetReleaseNotesDeliveryRequest,
) -> Response[Problem | ReleaseNotesDelivery]:
    """Send an app's release notes when a release takes over.

     Turns delivery on or replaces its channels. Each production release that takes over from then on is
    announced once. Webhooks get the notes when their event filter names release.notes.ready; without
    notify_channels at least one such webhook must exist. Needs the admin scope (a signed-in session or
    an admin key).

    Args:
        slug (str):
        body (SetReleaseNotesDeliveryRequest): The channels that get an app's release notes.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseNotesDelivery]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: SetReleaseNotesDeliveryRequest,
) -> Problem | ReleaseNotesDelivery | None:
    """Send an app's release notes when a release takes over.

     Turns delivery on or replaces its channels. Each production release that takes over from then on is
    announced once. Webhooks get the notes when their event filter names release.notes.ready; without
    notify_channels at least one such webhook must exist. Needs the admin scope (a signed-in session or
    an admin key).

    Args:
        slug (str):
        body (SetReleaseNotesDeliveryRequest): The channels that get an app's release notes.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseNotesDelivery
    """

    return sync_detailed(
        slug=slug,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: SetReleaseNotesDeliveryRequest,
) -> Response[Problem | ReleaseNotesDelivery]:
    """Send an app's release notes when a release takes over.

     Turns delivery on or replaces its channels. Each production release that takes over from then on is
    announced once. Webhooks get the notes when their event filter names release.notes.ready; without
    notify_channels at least one such webhook must exist. Needs the admin scope (a signed-in session or
    an admin key).

    Args:
        slug (str):
        body (SetReleaseNotesDeliveryRequest): The channels that get an app's release notes.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseNotesDelivery]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: SetReleaseNotesDeliveryRequest,
) -> Problem | ReleaseNotesDelivery | None:
    """Send an app's release notes when a release takes over.

     Turns delivery on or replaces its channels. Each production release that takes over from then on is
    announced once. Webhooks get the notes when their event filter names release.notes.ready; without
    notify_channels at least one such webhook must exist. Needs the admin scope (a signed-in session or
    an admin key).

    Args:
        slug (str):
        body (SetReleaseNotesDeliveryRequest): The channels that get an app's release notes.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseNotesDelivery
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            body=body,
        )
    ).parsed
