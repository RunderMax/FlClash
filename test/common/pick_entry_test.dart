import 'package:fl_clash/common/common.dart';
import 'package:fl_clash/common/pick_entry.dart';
import 'package:fl_clash/enum/enum.dart';
import 'package:fl_clash/models/models.dart';
import 'package:flutter_test/flutter_test.dart';

Group _selector(
  String name,
  List<String> members, {
  bool hidden = false,
  bool entry = false,
}) => Group(
  type: GroupType.Selector,
  name: name,
  hidden: hidden,
  entry: entry,
  all: [for (final member in members) Proxy(name: member, type: 'ss')],
);

void main() {
  // The subscription lists a group of notices first; the last rule sends
  // traffic to the second one.
  final info = _selector('Info', ['Expires soon', slothPicksGroup]);
  final main = _selector('Main', ['MY', slothPicksGroup], entry: true);
  final global = _selector(GroupName.GLOBAL.name, [
    'Main',
    slothPicksGroup,
  ], hidden: true);
  final groups = [global, info, main];
  const auto = PatchClashConfig(slothPickAuto: true);

  group('the group traffic enters by', () {
    test('is the one the last rule names, not the first offering picks', () {
      expect(pickHostGroup(groups)?.name, 'Main');
    });

    test('falls back to the first when the Core named none', () {
      final unnamed = [info, main.copyWith(entry: false)];
      expect(pickHostGroup(unnamed)?.name, 'Info');
    });

    test('is GLOBAL in global mode', () {
      expect(pickEntryGroup(groups, Mode.global)?.name, GroupName.GLOBAL.name);
    });
  });

  group('whether the picks carry traffic', () {
    test('follows the entry group, whatever a notice group points at', () {
      expect(
        picksCarryTraffic(groups, Mode.rule, {
          'Info': slothPicksGroup,
          'Main': 'MY',
        }),
        isFalse,
      );
      expect(
        picksCarryTraffic(groups, Mode.rule, {'Main': slothPicksGroup}),
        isTrue,
      );
    });

    test('cannot be told before the groups are known', () {
      expect(picksCarryTraffic(const [], Mode.rule, const {}), isNull);
    });
  });

  group('choosing by hand', () {
    test('a node in the entry group ends the automatic choice', () {
      expect(leavesAutoPick(auto, groups, 'Main', 'MY'), isTrue);
    });

    test('the picks themselves, or another group, leave it on', () {
      expect(leavesAutoPick(auto, groups, 'Main', slothPicksGroup), isFalse);
      expect(leavesAutoPick(auto, groups, 'Info', 'Expires soon'), isFalse);
    });

    test('nothing ends a choice that is not automatic', () {
      expect(
        leavesAutoPick(const PatchClashConfig(), groups, 'Main', 'MY'),
        isFalse,
      );
    });

    test('in global mode only GLOBAL counts', () {
      final config = auto.copyWith(mode: Mode.global);
      expect(leavesAutoPick(config, groups, 'Main', 'MY'), isFalse);
      expect(
        leavesAutoPick(config, groups, GroupName.GLOBAL.name, 'Main'),
        isTrue,
      );
    });
  });
}
