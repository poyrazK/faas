from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.account_response import AccountResponse
from ...models.agent_plan_upgrade_request import AgentPlanUpgradeRequest
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    *,
    body: AgentPlanUpgradeRequest,
    idempotency_key: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    if not isinstance(idempotency_key, Unset):
        headers["Idempotency-Key"] = idempotency_key

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/agent-connections/self/plan-upgrade",
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> AccountResponse | Problem | None:
    if response.status_code == 202:
        response_202 = AccountResponse.from_dict(response.json())

        return response_202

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

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 428:
        response_428 = Problem.from_dict(response.json())

        return response_428

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[AccountResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
    body: AgentPlanUpgradeRequest,
    idempotency_key: str | Unset = UNSET,
) -> Response[AccountResponse | Problem]:
    """Upgrade the account's plan as an agent.

     Moves the calling agent's account to a higher plan. Only an agent key
    can call it, and only for a personal account.

    A plan mandate that covers the plan lets the request through.
    Otherwise it answers 428 `approval_required` with a link a person
    opens to approve it, whatever kinds of approval the agent asks for;
    repeat the same request after they approve.

    Payment works as for a plan change: a subscription is charged the
    prorated difference now and the answer is 202 until the provider
    confirms it, a declined charge answers 402, and an account without a
    subscription gets 402 `payment_required` with a `checkout_url` for a
    person to open. A 402 here never carries `billing_portal_url`: a person
    opens the billing portal themselves. A plan that is not higher answers
    409. Repeating an accepted request with the same `Idempotency-Key`
    returns the first answer, even after the plan changed. Answers 404 on
    accounts without agent plan purchases.

    Args:
        idempotency_key (str | Unset):
        body (AgentPlanUpgradeRequest): The plan an agent moves its account to.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AccountResponse | Problem]
    """

    kwargs = _get_kwargs(
        body=body,
        idempotency_key=idempotency_key,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
    body: AgentPlanUpgradeRequest,
    idempotency_key: str | Unset = UNSET,
) -> AccountResponse | Problem | None:
    """Upgrade the account's plan as an agent.

     Moves the calling agent's account to a higher plan. Only an agent key
    can call it, and only for a personal account.

    A plan mandate that covers the plan lets the request through.
    Otherwise it answers 428 `approval_required` with a link a person
    opens to approve it, whatever kinds of approval the agent asks for;
    repeat the same request after they approve.

    Payment works as for a plan change: a subscription is charged the
    prorated difference now and the answer is 202 until the provider
    confirms it, a declined charge answers 402, and an account without a
    subscription gets 402 `payment_required` with a `checkout_url` for a
    person to open. A 402 here never carries `billing_portal_url`: a person
    opens the billing portal themselves. A plan that is not higher answers
    409. Repeating an accepted request with the same `Idempotency-Key`
    returns the first answer, even after the plan changed. Answers 404 on
    accounts without agent plan purchases.

    Args:
        idempotency_key (str | Unset):
        body (AgentPlanUpgradeRequest): The plan an agent moves its account to.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AccountResponse | Problem
    """

    return sync_detailed(
        client=client,
        body=body,
        idempotency_key=idempotency_key,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    body: AgentPlanUpgradeRequest,
    idempotency_key: str | Unset = UNSET,
) -> Response[AccountResponse | Problem]:
    """Upgrade the account's plan as an agent.

     Moves the calling agent's account to a higher plan. Only an agent key
    can call it, and only for a personal account.

    A plan mandate that covers the plan lets the request through.
    Otherwise it answers 428 `approval_required` with a link a person
    opens to approve it, whatever kinds of approval the agent asks for;
    repeat the same request after they approve.

    Payment works as for a plan change: a subscription is charged the
    prorated difference now and the answer is 202 until the provider
    confirms it, a declined charge answers 402, and an account without a
    subscription gets 402 `payment_required` with a `checkout_url` for a
    person to open. A 402 here never carries `billing_portal_url`: a person
    opens the billing portal themselves. A plan that is not higher answers
    409. Repeating an accepted request with the same `Idempotency-Key`
    returns the first answer, even after the plan changed. Answers 404 on
    accounts without agent plan purchases.

    Args:
        idempotency_key (str | Unset):
        body (AgentPlanUpgradeRequest): The plan an agent moves its account to.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AccountResponse | Problem]
    """

    kwargs = _get_kwargs(
        body=body,
        idempotency_key=idempotency_key,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    body: AgentPlanUpgradeRequest,
    idempotency_key: str | Unset = UNSET,
) -> AccountResponse | Problem | None:
    """Upgrade the account's plan as an agent.

     Moves the calling agent's account to a higher plan. Only an agent key
    can call it, and only for a personal account.

    A plan mandate that covers the plan lets the request through.
    Otherwise it answers 428 `approval_required` with a link a person
    opens to approve it, whatever kinds of approval the agent asks for;
    repeat the same request after they approve.

    Payment works as for a plan change: a subscription is charged the
    prorated difference now and the answer is 202 until the provider
    confirms it, a declined charge answers 402, and an account without a
    subscription gets 402 `payment_required` with a `checkout_url` for a
    person to open. A 402 here never carries `billing_portal_url`: a person
    opens the billing portal themselves. A plan that is not higher answers
    409. Repeating an accepted request with the same `Idempotency-Key`
    returns the first answer, even after the plan changed. Answers 404 on
    accounts without agent plan purchases.

    Args:
        idempotency_key (str | Unset):
        body (AgentPlanUpgradeRequest): The plan an agent moves its account to.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AccountResponse | Problem
    """

    return (
        await asyncio_detailed(
            client=client,
            body=body,
            idempotency_key=idempotency_key,
        )
    ).parsed
