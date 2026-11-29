import 'dart:ui';

import 'package:fl_clash/common/common.dart';
import 'package:fl_clash/l10n/l10n.dart';
import 'package:fl_clash/models/models.dart';
import 'package:fl_clash/providers/providers.dart';
import 'package:fl_clash/providers/slothive.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:riverpod/riverpod.dart';

TrackerInfo _from(String user) => TrackerInfo(
  id: user,
  start: DateTime(2026),
  metadata: Metadata(inboundUser: user),
  chains: const ['JP-01'],
  rule: 'Match',
  rulePayload: '',
);

void main() {
  late ProviderContainer container;

  setUpAll(() => AppLocalizations.load(const Locale('en')));

  setUp(() {
    container = ProviderContainer();
    addTearDown(container.dispose);
    container.listen(appSettingProvider, (_, _) {});
    container.listen(slothiveLanesProvider, (_, _) {});
  });

  AppSettingProps setting() => container.read(appSettingProvider);
  List<String> lanes() => [
    for (final lane in container.read(slothiveLanesProvider))
      '${lane.key}:${lane.state.name}',
  ];

  test(
    'follows the desk, and keeps what it knew when the desk is silent',
    () async {
      final desk = container.read(slothiveDeskProvider.notifier);
      desk.ask = () async => (
        on: false,
        lanes: {'slothive-chatgpt': 'ChatGPT', 'slothive-claude': 'Claude'},
      );
      await desk.refresh();

      expect(setting().slothiveOn, isFalse);
      expect(lanes(), [
        '${SlothiveService.entrance.key}:listed',
        '${SlothiveService.chatGpt.key}:listed',
        '@SLOTHIVE claude:listed',
      ]);

      desk.ask = () async => null;
      await desk.refresh();
      expect(lanes(), hasLength(3));

      desk.ask = () async => (on: true, lanes: {'slothive-chatgpt': 'ChatGPT'});
      await desk.refresh();
      expect(setting().slothiveOn, isTrue);
      expect(lanes().last, '@SLOTHIVE claude:gone');

      desk.forget('slothive-claude');
      expect(lanes(), hasLength(2));
    },
  );

  test('takes in a lane seen at work and remembers it', () async {
    final desk = container.read(slothiveDeskProvider.notifier);
    desk.ask = () async => (on: true, lanes: {'slothive-chatgpt': 'ChatGPT'});
    await desk.refresh();

    container.read(requestsProvider.notifier).value = FixedList<TrackerInfo>(
      10,
      list: [_from('slothive-new'), _from('someone-else'), _from('')],
    );
    await Future<void>.delayed(Duration.zero);

    expect(lanes().last, '@SLOTHIVE new:found');
    expect(setting().slothiveLanes['slothive-new'], 'new');

    container.read(requestsProvider.notifier).value = FixedList<TrackerInfo>(
      10,
    );
    await Future<void>.delayed(Duration.zero);
    expect(lanes().last, '@SLOTHIVE new:gone');
  });

  test(
    'a lane with a route stays, dimmed, though the desk never named it',
    () async {
      container
          .read(patchClashConfigProvider.notifier)
          .update(
            (state) => state.copyWith(
              slothAppRoutes: {
                SlothiveService.otherAi.key: 'DIRECT',
                '@Site': 'DIRECT',
              },
            ),
          );
      final desk = container.read(slothiveDeskProvider.notifier);
      desk.ask = () async => (on: true, lanes: {'slothive-chatgpt': 'ChatGPT'});
      await desk.refresh();

      expect(lanes(), [
        '${SlothiveService.entrance.key}:listed',
        '${SlothiveService.chatGpt.key}:listed',
        '${SlothiveService.otherAi.key}:gone',
      ]);
    },
  );
}
