import 'package:collection/collection.dart';
import 'package:fl_clash/common/app_routes.dart';
import 'package:fl_clash/common/constant.dart';
import 'package:fl_clash/enum/enum.dart';
import 'package:fl_clash/models/models.dart';

bool offersPicks(Group group) =>
    group.type == GroupType.Selector &&
    !group.name.startsWith(appPicksGroupPrefix) &&
    group.all.any((proxy) => proxy.name == slothPicksGroup);

bool isBuiltInGlobal(Group group) =>
    group.name == GroupName.GLOBAL.name && group.hidden == true;

/// The picks are offered in every select group, so the first may carry nothing.
Group? pickHostGroup(List<Group> groups) {
  final offering = groups.where(
    (group) => !isBuiltInGlobal(group) && offersPicks(group),
  );
  return offering.firstWhereOrNull((group) => group.entry) ??
      offering.firstOrNull;
}

Group? pickEntryGroup(List<Group> groups, Mode mode) => mode == Mode.global
    ? groups.getGroup(GroupName.GLOBAL.name)
    : pickHostGroup(groups);

/// Whether the picks carry the traffic now; null while that cannot be told.
bool? picksCarryTraffic(
  List<Group> groups,
  Mode mode,
  Map<String, String> selectedMap,
) {
  final entry = pickEntryGroup(groups, mode);
  if (entry == null) return null;
  return entry.getCurrentSelectedName(selectedMap[entry.name] ?? '') ==
      slothPicksGroup;
}

bool leavesAutoPick(
  PatchClashConfig config,
  List<Group> groups,
  String groupName,
  String proxyName,
) =>
    config.slothPickAuto &&
    proxyName != slothPicksGroup &&
    pickEntryGroup(groups, config.mode)?.name == groupName;
