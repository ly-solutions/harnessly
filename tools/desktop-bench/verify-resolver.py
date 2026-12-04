"""Check which resolver the signed picker used and timestamp its network activity."""

import json
import shlex
import sys
from datetime import datetime, timezone
from pathlib import Path


proof = Path(sys.argv[1])
mode = sys.argv[2]
trace = json.loads((proof / 'startup-netlog.json').read_text())
constants = trace['constants']
event_names = {number: name for name, number in constants['logEventTypes'].items()}
offset = int(constants['timeTickOffset'])
begin = constants['logEventPhase']['PHASE_BEGIN']
assert trace['events'], 'NetLog has no events'
command = shlex.split(constants['clientInfo']['command_line'])
disabled = next(arg.split('=', 1)[1].split(',') for arg in command if arg.startswith('--disable-features='))
resolver_flags = {'AsyncDns', 'DnsOverHttpsUpgrade'} & set(disabled)
assert resolver_flags == ({'AsyncDns', 'DnsOverHttpsUpgrade'} if mode == 'after' else set()), (
    f'{mode} ran with an unexpected Chromium resolver configuration: {sorted(resolver_flags)}'
)

system_tasks = 0
dns_datagrams = 0
secure_queries = 0
configurations = []
events = []
for event in trace['events']:
    kind = event_names[event['type']]
    params = event.get('params', {})
    address = params.get('address', '')
    timestamp = datetime.fromtimestamp((int(event['time']) + offset) / 1000, timezone.utc)
    if kind == 'HOST_RESOLVER_SYSTEM_TASK' and event['phase'] == begin:
        system_tasks += 1
    elif kind == 'DNS_TRANSACTION_HTTPS_ATTEMPT':
        secure_queries += 1
    elif kind == 'DNS_CONFIG_CHANGED' and 'can_use_secure_dns_transactions' in params:
        configurations.append(params)
    elif kind == 'UDP_CONNECT' and address:
        if address.endswith(':53'):
            dns_datagrams += 1
        if address.endswith(':53') or address == '[2001:4860:4860::8888]:443':
            events.append(f'{timestamp.isoformat(timespec="milliseconds")} {kind} {address}')

messages = [
    f'{mode}: system resolver tasks={system_tasks}, Chromium UDP DNS sockets={dns_datagrams}, '
    f'Chromium DoH requests={secure_queries}',
    *events,
]
for config in configurations:
    messages.append(
        f'DNS config: mode={config["secure_dns_mode"]} '
        f'automatic upgrade={config["allow_dns_over_https_upgrade"]} '
        f'secure DNS available={config["can_use_secure_dns_transactions"]}'
    )
report = '\n'.join(messages) + '\n'
print(report, end='')

if mode == 'after':
    assert system_tasks, 'The system resolver was not exercised'
    assert not dns_datagrams, 'Chromium opened its own UDP DNS socket'
    assert not secure_queries, 'Chromium sent a DoH request'
    assert configurations, 'NetLog reported no DNS configuration'
    config = configurations[-1]
    assert not config['can_use_secure_dns_transactions'], 'Chromium Secure DNS is still available'
    assert not config['allow_dns_over_https_upgrade'], 'Chromium still upgrades DNS to HTTPS'

(proof / 'resolver-report.txt').write_text(report)
