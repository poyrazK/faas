from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.preview_inspection import PreviewInspection
from ...models.preview_inspection_result import PreviewInspectionResult
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    *,
    body: PreviewInspection,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/preview-request".format(
            slug=quote(str(slug), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PreviewInspectionResult | Problem | None:
    if response.status_code == 200:
        response_200 = PreviewInspectionResult.from_dict(response.json())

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
) -> Response[PreviewInspectionResult | Problem]:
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
    body: PreviewInspection,
) -> Response[PreviewInspectionResult | Problem]:
    """Inspect a protected PR preview deployment with GET or HEAD.

     Requires deploy access or an app-agent previews:request grant for the
    production parent app. Supply a PR number or an exact deployment UUID.
    The optional workload selects a member of the recorded PR preview.
    Requests for a sibling workload also require access to its production
    app. A PR number selects the workload's deployment from one ready
    preview snapshot. A selected deployment that stops serving returns
    409. The request can wake the preview and execute application code.
    Set trace to receive a request ID and, on debugger-enabled plans, a
    retained evidence lookup.

    Args:
        slug (str):
        body (PreviewInspection): Select a serving PR preview workload by PR number or exact
            deployment UUID.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewInspectionResult | Problem]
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
    body: PreviewInspection,
) -> PreviewInspectionResult | Problem | None:
    """Inspect a protected PR preview deployment with GET or HEAD.

     Requires deploy access or an app-agent previews:request grant for the
    production parent app. Supply a PR number or an exact deployment UUID.
    The optional workload selects a member of the recorded PR preview.
    Requests for a sibling workload also require access to its production
    app. A PR number selects the workload's deployment from one ready
    preview snapshot. A selected deployment that stops serving returns
    409. The request can wake the preview and execute application code.
    Set trace to receive a request ID and, on debugger-enabled plans, a
    retained evidence lookup.

    Args:
        slug (str):
        body (PreviewInspection): Select a serving PR preview workload by PR number or exact
            deployment UUID.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewInspectionResult | Problem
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
    body: PreviewInspection,
) -> Response[PreviewInspectionResult | Problem]:
    """Inspect a protected PR preview deployment with GET or HEAD.

     Requires deploy access or an app-agent previews:request grant for the
    production parent app. Supply a PR number or an exact deployment UUID.
    The optional workload selects a member of the recorded PR preview.
    Requests for a sibling workload also require access to its production
    app. A PR number selects the workload's deployment from one ready
    preview snapshot. A selected deployment that stops serving returns
    409. The request can wake the preview and execute application code.
    Set trace to receive a request ID and, on debugger-enabled plans, a
    retained evidence lookup.

    Args:
        slug (str):
        body (PreviewInspection): Select a serving PR preview workload by PR number or exact
            deployment UUID.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewInspectionResult | Problem]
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
    body: PreviewInspection,
) -> PreviewInspectionResult | Problem | None:
    """Inspect a protected PR preview deployment with GET or HEAD.

     Requires deploy access or an app-agent previews:request grant for the
    production parent app. Supply a PR number or an exact deployment UUID.
    The optional workload selects a member of the recorded PR preview.
    Requests for a sibling workload also require access to its production
    app. A PR number selects the workload's deployment from one ready
    preview snapshot. A selected deployment that stops serving returns
    409. The request can wake the preview and execute application code.
    Set trace to receive a request ID and, on debugger-enabled plans, a
    retained evidence lookup.

    Args:
        slug (str):
        body (PreviewInspection): Select a serving PR preview workload by PR number or exact
            deployment UUID.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewInspectionResult | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            body=body,
        )
    ).parsed
