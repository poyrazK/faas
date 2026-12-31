from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.ingest_issue_browser_events_request import IngestIssueBrowserEventsRequest
from ...models.issue_browser_events_response import IssueBrowserEventsResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    *,
    body: IngestIssueBrowserEventsRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/issue-events/browser",
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> IssueBrowserEventsResponse | Problem | None:
    if response.status_code == 200:
        response_200 = IssueBrowserEventsResponse.from_dict(response.json())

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
) -> Response[IssueBrowserEventsResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient,
    body: IngestIssueBrowserEventsRequest,
) -> Response[IssueBrowserEventsResponse | Problem]:
    """Report a web page's errors with a browser key.

     1 to 10 errors in at most 64 KiB, from one of the key's allowed origins. Query strings and fragments
    are removed from every address, and only the browser's name and major version are kept from User-
    Agent. Browser errors open their own issues, never count as verified customer impact, and use at
    most half of each Issues limit. An event that names no deployment is filed under the environment's
    live one. Sending an event ID again records it once.

    Args:
        body (IngestIssueBrowserEventsRequest): A batch of a web page's errors.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[IssueBrowserEventsResponse | Problem]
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
    body: IngestIssueBrowserEventsRequest,
) -> IssueBrowserEventsResponse | Problem | None:
    """Report a web page's errors with a browser key.

     1 to 10 errors in at most 64 KiB, from one of the key's allowed origins. Query strings and fragments
    are removed from every address, and only the browser's name and major version are kept from User-
    Agent. Browser errors open their own issues, never count as verified customer impact, and use at
    most half of each Issues limit. An event that names no deployment is filed under the environment's
    live one. Sending an event ID again records it once.

    Args:
        body (IngestIssueBrowserEventsRequest): A batch of a web page's errors.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        IssueBrowserEventsResponse | Problem
    """

    return sync_detailed(
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient,
    body: IngestIssueBrowserEventsRequest,
) -> Response[IssueBrowserEventsResponse | Problem]:
    """Report a web page's errors with a browser key.

     1 to 10 errors in at most 64 KiB, from one of the key's allowed origins. Query strings and fragments
    are removed from every address, and only the browser's name and major version are kept from User-
    Agent. Browser errors open their own issues, never count as verified customer impact, and use at
    most half of each Issues limit. An event that names no deployment is filed under the environment's
    live one. Sending an event ID again records it once.

    Args:
        body (IngestIssueBrowserEventsRequest): A batch of a web page's errors.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[IssueBrowserEventsResponse | Problem]
    """

    kwargs = _get_kwargs(
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient,
    body: IngestIssueBrowserEventsRequest,
) -> IssueBrowserEventsResponse | Problem | None:
    """Report a web page's errors with a browser key.

     1 to 10 errors in at most 64 KiB, from one of the key's allowed origins. Query strings and fragments
    are removed from every address, and only the browser's name and major version are kept from User-
    Agent. Browser errors open their own issues, never count as verified customer impact, and use at
    most half of each Issues limit. An event that names no deployment is filed under the environment's
    live one. Sending an event ID again records it once.

    Args:
        body (IngestIssueBrowserEventsRequest): A batch of a web page's errors.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        IssueBrowserEventsResponse | Problem
    """

    return (
        await asyncio_detailed(
            client=client,
            body=body,
        )
    ).parsed
