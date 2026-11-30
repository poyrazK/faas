from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.route_regression_evidence import RouteRegressionEvidence
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    incident: UUID,
    *,
    customer_details: bool | Unset = False,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["customer_details"] = customer_details

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/route-monitor/regressions/{incident}".format(
            slug=quote(str(slug), safe=""),
            incident=quote(str(incident), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | RouteRegressionEvidence | None:
    if response.status_code == 200:
        response_200 = RouteRegressionEvidence.from_dict(response.json())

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
) -> Response[Problem | RouteRegressionEvidence]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    incident: UUID,
    *,
    client: AuthenticatedClient | Client,
    customer_details: bool | Unset = False,
) -> Response[Problem | RouteRegressionEvidence]:
    """Read saved route regression evidence.

     Returns the first saved comparison and bounded material updates for an app's route regression. Saved
    path counts remain available after request retention expires.

    Args:
        slug (str):
        incident (UUID):
        customer_details (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RouteRegressionEvidence]
    """

    kwargs = _get_kwargs(
        slug=slug,
        incident=incident,
        customer_details=customer_details,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    incident: UUID,
    *,
    client: AuthenticatedClient | Client,
    customer_details: bool | Unset = False,
) -> Problem | RouteRegressionEvidence | None:
    """Read saved route regression evidence.

     Returns the first saved comparison and bounded material updates for an app's route regression. Saved
    path counts remain available after request retention expires.

    Args:
        slug (str):
        incident (UUID):
        customer_details (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RouteRegressionEvidence
    """

    return sync_detailed(
        slug=slug,
        incident=incident,
        client=client,
        customer_details=customer_details,
    ).parsed


async def asyncio_detailed(
    slug: str,
    incident: UUID,
    *,
    client: AuthenticatedClient | Client,
    customer_details: bool | Unset = False,
) -> Response[Problem | RouteRegressionEvidence]:
    """Read saved route regression evidence.

     Returns the first saved comparison and bounded material updates for an app's route regression. Saved
    path counts remain available after request retention expires.

    Args:
        slug (str):
        incident (UUID):
        customer_details (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RouteRegressionEvidence]
    """

    kwargs = _get_kwargs(
        slug=slug,
        incident=incident,
        customer_details=customer_details,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    incident: UUID,
    *,
    client: AuthenticatedClient | Client,
    customer_details: bool | Unset = False,
) -> Problem | RouteRegressionEvidence | None:
    """Read saved route regression evidence.

     Returns the first saved comparison and bounded material updates for an app's route regression. Saved
    path counts remain available after request retention expires.

    Args:
        slug (str):
        incident (UUID):
        customer_details (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RouteRegressionEvidence
    """

    return (
        await asyncio_detailed(
            slug=slug,
            incident=incident,
            client=client,
            customer_details=customer_details,
        )
    ).parsed
