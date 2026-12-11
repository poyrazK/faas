from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.financial_costs_response import FinancialCostsResponse
from ...models.get_org_financial_costs_by import GetOrgFinancialCostsBy
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    month: str | Unset = UNSET,
    by: GetOrgFinancialCostsBy | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["month"] = month

    json_by: str | Unset = UNSET
    if not isinstance(by, Unset):
        json_by = by

    params["by"] = json_by

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{slug}/billing/costs".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> FinancialCostsResponse | Problem | None:
    if response.status_code == 200:
        response_200 = FinancialCostsResponse.from_dict(response.json())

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

    if response.status_code == 422:
        response_422 = Problem.from_dict(response.json())

        return response_422

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[FinancialCostsResponse | Problem]:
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
    month: str | Unset = UNSET,
    by: GetOrgFinancialCostsBy | Unset = UNSET,
) -> Response[FinancialCostsResponse | Problem]:
    """Read the organization's attributable usage costs.

     Requires current organization membership, usage:read and session MFA.
    An organization that owns its resources pays for its apps, so their
    usage evidence is recorded under it rather than under the members who
    created them. Same report as GET /v1/billing/costs, for the organization.

    Args:
        slug (str):
        month (str | Unset):
        by (GetOrgFinancialCostsBy | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[FinancialCostsResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        month=month,
        by=by,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    month: str | Unset = UNSET,
    by: GetOrgFinancialCostsBy | Unset = UNSET,
) -> FinancialCostsResponse | Problem | None:
    """Read the organization's attributable usage costs.

     Requires current organization membership, usage:read and session MFA.
    An organization that owns its resources pays for its apps, so their
    usage evidence is recorded under it rather than under the members who
    created them. Same report as GET /v1/billing/costs, for the organization.

    Args:
        slug (str):
        month (str | Unset):
        by (GetOrgFinancialCostsBy | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        FinancialCostsResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        month=month,
        by=by,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    month: str | Unset = UNSET,
    by: GetOrgFinancialCostsBy | Unset = UNSET,
) -> Response[FinancialCostsResponse | Problem]:
    """Read the organization's attributable usage costs.

     Requires current organization membership, usage:read and session MFA.
    An organization that owns its resources pays for its apps, so their
    usage evidence is recorded under it rather than under the members who
    created them. Same report as GET /v1/billing/costs, for the organization.

    Args:
        slug (str):
        month (str | Unset):
        by (GetOrgFinancialCostsBy | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[FinancialCostsResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        month=month,
        by=by,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    month: str | Unset = UNSET,
    by: GetOrgFinancialCostsBy | Unset = UNSET,
) -> FinancialCostsResponse | Problem | None:
    """Read the organization's attributable usage costs.

     Requires current organization membership, usage:read and session MFA.
    An organization that owns its resources pays for its apps, so their
    usage evidence is recorded under it rather than under the members who
    created them. Same report as GET /v1/billing/costs, for the organization.

    Args:
        slug (str):
        month (str | Unset):
        by (GetOrgFinancialCostsBy | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        FinancialCostsResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            month=month,
            by=by,
        )
    ).parsed
