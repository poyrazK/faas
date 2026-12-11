from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.preview_url_inspection import PreviewURLInspection
from ...models.preview_url_inspection_result import PreviewURLInspectionResult
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    *,
    body: PreviewURLInspection,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/previews/request",
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PreviewURLInspectionResult | Problem | None:
    if response.status_code == 200:
        response_200 = PreviewURLInspectionResult.from_dict(response.json())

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
) -> Response[PreviewURLInspectionResult | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
    body: PreviewURLInspection,
) -> Response[PreviewURLInspectionResult | Problem]:
    """Inspect a protected PR preview from a Gregale URL.

     Resolves a platform-managed PR preview URL or deployment-specific
    preview URL through the deployment registry. Supply path with an exact
    Gregale dashboard preview deployment link to test that release. Uses
    the caller's preview access and pins the release before sending GET or HEAD.
    Returns the release evidence and arguments to repeat the exact request.
    Set trace to capture diagnostics for the selected release.

    Args:
        body (PreviewURLInspection): Select a private preview workload and an app-relative request
            to inspect.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewURLInspectionResult | Problem]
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
    body: PreviewURLInspection,
) -> PreviewURLInspectionResult | Problem | None:
    """Inspect a protected PR preview from a Gregale URL.

     Resolves a platform-managed PR preview URL or deployment-specific
    preview URL through the deployment registry. Supply path with an exact
    Gregale dashboard preview deployment link to test that release. Uses
    the caller's preview access and pins the release before sending GET or HEAD.
    Returns the release evidence and arguments to repeat the exact request.
    Set trace to capture diagnostics for the selected release.

    Args:
        body (PreviewURLInspection): Select a private preview workload and an app-relative request
            to inspect.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewURLInspectionResult | Problem
    """

    return sync_detailed(
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    body: PreviewURLInspection,
) -> Response[PreviewURLInspectionResult | Problem]:
    """Inspect a protected PR preview from a Gregale URL.

     Resolves a platform-managed PR preview URL or deployment-specific
    preview URL through the deployment registry. Supply path with an exact
    Gregale dashboard preview deployment link to test that release. Uses
    the caller's preview access and pins the release before sending GET or HEAD.
    Returns the release evidence and arguments to repeat the exact request.
    Set trace to capture diagnostics for the selected release.

    Args:
        body (PreviewURLInspection): Select a private preview workload and an app-relative request
            to inspect.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewURLInspectionResult | Problem]
    """

    kwargs = _get_kwargs(
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    body: PreviewURLInspection,
) -> PreviewURLInspectionResult | Problem | None:
    """Inspect a protected PR preview from a Gregale URL.

     Resolves a platform-managed PR preview URL or deployment-specific
    preview URL through the deployment registry. Supply path with an exact
    Gregale dashboard preview deployment link to test that release. Uses
    the caller's preview access and pins the release before sending GET or HEAD.
    Returns the release evidence and arguments to repeat the exact request.
    Set trace to capture diagnostics for the selected release.

    Args:
        body (PreviewURLInspection): Select a private preview workload and an app-relative request
            to inspect.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewURLInspectionResult | Problem
    """

    return (
        await asyncio_detailed(
            client=client,
            body=body,
        )
    ).parsed
