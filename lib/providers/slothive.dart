import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:fl_clash/common/common.dart';
import 'package:flutter/foundation.dart';
import 'package:riverpod_annotation/riverpod_annotation.dart';

import 'app.dart';
import 'config.dart';

part 'generated/slothive.g.dart';

/// Where the desk answers on this machine; it answers no one else.
final slothiveLanesUri = Uri.parse('http://127.0.0.1:8000/slothive/lanes');

const _askEvery = Duration(minutes: 5);
const _askTimeout = Duration(seconds: 3);
const _maxReply = 64 * 1024;

/// Asks the desk directly: the system proxy would send the question back
/// through the Core.
Future<SlothiveReply?> askSlothiveDesk() async {
  final client = HttpClient()
    ..findProxy = ((_) => 'DIRECT')
    ..connectionTimeout = _askTimeout;
  try {
    final request = await client.getUrl(slothiveLanesUri).timeout(_askTimeout);
    final response = await request.close().timeout(_askTimeout);
    if (response.statusCode != HttpStatus.ok) return null;
    final bytes = <int>[];
    await for (final chunk in response.timeout(_askTimeout)) {
      bytes.addAll(chunk);
      if (bytes.length > _maxReply) return null;
    }
    return parseSlothiveReply(jsonDecode(utf8.decode(bytes)));
  } on Object catch (_) {
    return null;
  } finally {
    client.close(force: true);
  }
}

@riverpod
Set<String> slothiveSeen(Ref ref) {
  final requests = ref.watch(requestsProvider);
  return {
    for (var index = 0; index < requests.length; index++)
      if (isSlothiveUser(requests[index].metadata.inboundUser))
        requests[index].metadata.inboundUser,
  };
}

/// Asks the desk now and then and takes in lanes seen at work; a silent desk
/// leaves what was known as it was.
@Riverpod(keepAlive: true)
class SlothiveDesk extends _$SlothiveDesk {
  @visibleForTesting
  Future<SlothiveReply?> Function() ask = askSlothiveDesk;

  @override
  void build() {
    if (!system.isDesktop) return;
    final timer = Timer.periodic(_askEvery, (_) => unawaited(refresh()));
    ref.onDispose(timer.cancel);
    ref.listen(slothiveSeenProvider, (_, seen) => _keep(seen));
    unawaited(refresh());
  }

  Future<void> refresh() async {
    final reply = await ask();
    if (reply == null || !ref.mounted) return;
    ref
        .read(appSettingProvider.notifier)
        .update(
          (state) => state.copyWith(
            slothiveLanes: {...state.slothiveLanes, ...reply.lanes},
            slothiveListed: reply.lanes.keys.toList(),
            slothiveOn: reply.on,
          ),
        );
  }

  void _keep(Set<String> seen) {
    final known = ref.read(appSettingProvider).slothiveLanes;
    final added = {
      for (final user in seen)
        if (!known.containsKey(user) &&
            SlothiveService.of(slothiveKeyOf(user)) == null)
          user: user.substring(slothivePrefix.length),
    };
    if (added.isEmpty) return;
    ref
        .read(appSettingProvider.notifier)
        .update(
          (state) =>
              state.copyWith(slothiveLanes: {...state.slothiveLanes, ...added}),
        );
  }

  void forget(String user) {
    ref
        .read(appSettingProvider.notifier)
        .update(
          (state) => state.copyWith(
            slothiveLanes: {...state.slothiveLanes}..remove(user),
          ),
        );
  }
}

const _inUser = 'IN-USER,';

Map<String, String> get _builtIn => {
  for (final service in SlothiveService.values)
    if (service != SlothiveService.entrance)
      service.matcher.substring(_inUser.length): service.name,
};

@riverpod
List<SlothiveLane> slothiveLanes(Ref ref) {
  final setting = ref.watch(appSettingProvider);
  final builtIn = _builtIn;
  // A lane with a route is never lost from sight, whatever else forgot it.
  final routed = <String, String>{};
  for (final key in ref.watch(patchClashConfigProvider).slothAppRoutes.keys) {
    final matcher = slothiveMatcherOf(key);
    if (matcher == null || !matcher.startsWith(_inUser)) continue;
    final user = matcher.substring(_inUser.length);
    routed[user] = builtIn[user] ?? user.substring(slothivePrefix.length);
  }
  final lanes = mergeSlothiveLanes(
    known: {...routed, ...setting.slothiveLanes},
    listed: setting.slothiveListed,
    seen: ref.watch(slothiveSeenProvider),
    builtIn: builtIn,
  );
  return [
    SlothiveLane(
      key: SlothiveService.entrance.key,
      name: SlothiveService.entrance.name,
    ),
    for (final lane in lanes)
      SlothiveLane(
        key: slothiveKeyOf(lane.user),
        name: lane.name,
        state: lane.state,
        user: lane.user,
      ),
  ];
}
