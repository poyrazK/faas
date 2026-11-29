from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.env_exec_response import EnvExecResponse
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    scope: str | Unset = UNSET,
    gregale_mfa_code: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    if not isinstance(gregale_mfa_code, Unset):
        headers["Gregale-MFA-Code"] = gregale_mfa_code

    params: dict[str, Any] = {}

    params["scope"] = scope

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/env/exec".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> EnvExecResponse | Problem | None:
    if response.status_code == 200:
        response_200 = EnvExecResponse.from_dict(response.json())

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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[EnvExecResponse | Problem]:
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
    scope: str | Unset = UNSET,
    gregale_mfa_code: str | Unset = UNSET,
) -> Response[EnvExecResponse | Problem]:
    """Open a non-production environment's values for a local command.

     Returns every variable of a non-production scope, sealed values
    included, for `gregale env exec` (ADR-20261128195037 §3). The caller
    is a person: a browser session that passed an authenticator check in
    the last 15 minutes, or their own full-access key with a current code
    in `Gregale-MFA-Code`. Deploy tokens, agent connections and limited
    keys are refused. Production and
    protected environments are always refused. Owners and admins only.
    Each open is audited and limited per person per hour. The answer is
    sent with `Cache-Control: no-store`.

    Args:
        slug (str):
        scope (str | Unset):
        gregale_mfa_code (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EnvExecResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        scope=scope,
        gregale_mfa_code=gregale_mfa_code,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    scope: str | Unset = UNSET,
    gregale_mfa_code: str | Unset = UNSET,
) -> EnvExecResponse | Problem | None:
    """Open a non-production environment's values for a local command.

     Returns every variable of a non-production scope, sealed values
    included, for `gregale env exec` (ADR-20261128195037 §3). The caller
    is a person: a browser session that passed an authenticator check in
    the last 15 minutes, or their own full-access key with a current code
    in `Gregale-MFA-Code`. Deploy tokens, agent connections and limited
    keys are refused. Production and
    protected environments are always refused. Owners and admins only.
    Each open is audited and limited per person per hour. The answer is
    sent with `Cache-Control: no-store`.

    Args:
        slug (str):
        scope (str | Unset):
        gregale_mfa_code (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EnvExecResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        scope=scope,
        gregale_mfa_code=gregale_mfa_code,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    scope: str | Unset = UNSET,
    gregale_mfa_code: str | Unset = UNSET,
) -> Response[EnvExecResponse | Problem]:
    """Open a non-production environment's values for a local command.

     Returns every variable of a non-production scope, sealed values
    included, for `gregale env exec` (ADR-20261128195037 §3). The caller
    is a person: a browser session that passed an authenticator check in
    the last 15 minutes, or their own full-access key with a current code
    in `Gregale-MFA-Code`. Deploy tokens, agent connections and limited
    keys are refused. Production and
    protected environments are always refused. Owners and admins only.
    Each open is audited and limited per person per hour. The answer is
    sent with `Cache-Control: no-store`.

    Args:
        slug (str):
        scope (str | Unset):
        gregale_mfa_code (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EnvExecResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        scope=scope,
        gregale_mfa_code=gregale_mfa_code,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    scope: str | Unset = UNSET,
    gregale_mfa_code: str | Unset = UNSET,
) -> EnvExecResponse | Problem | None:
    """Open a non-production environment's values for a local command.

     Returns every variable of a non-production scope, sealed values
    included, for `gregale env exec` (ADR-20261128195037 §3). The caller
    is a person: a browser session that passed an authenticator check in
    the last 15 minutes, or their own full-access key with a current code
    in `Gregale-MFA-Code`. Deploy tokens, agent connections and limited
    keys are refused. Production and
    protected environments are always refused. Owners and admins only.
    Each open is audited and limited per person per hour. The answer is
    sent with `Cache-Control: no-store`.

    Args:
        slug (str):
        scope (str | Unset):
        gregale_mfa_code (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EnvExecResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            scope=scope,
            gregale_mfa_code=gregale_mfa_code,
        )
    ).parsed
