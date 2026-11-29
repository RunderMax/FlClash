import 'package:fl_clash/models/models.dart';

const slothiveName = 'SLOTHIVE';

/// Services of the SLOTHIVE desk, each a proxy user of its own on the mixed
/// port; the user names are kept in step with the desk.
enum SlothiveService {
  entrance('Entrance', 'PROCESS-NAME,cloudflared'),
  chatGpt('ChatGPT', 'IN-USER,slothive-chatgpt'),
  deepSeek('DeepSeek', 'IN-USER,slothive-deepseek'),
  openRouter('OpenRouter', 'IN-USER,slothive-openrouter'),
  otherAi('AI', 'IN-USER,slothive-ai'),
  search('Search', 'IN-USER,slothive-search'),
  web('Web', 'IN-USER,slothive-web'),
  mailSend('Mail Send', 'IN-USER,slothive-mail-send'),
  mailFetch('Mail Fetch', 'IN-USER,slothive-mail-fetch'),
  whatsApp('WhatsApp', 'IN-USER,slothive-whatsapp'),
  market('Market', 'IN-USER,slothive-market');

  const SlothiveService(this.id, this.matcher);

  final String id;
  final String matcher;

  String get key => '@$slothiveName $id';

  static SlothiveService? of(String key) {
    for (final service in values) {
      if (service.key == key) return service;
    }
    return null;
  }
}

const slothivePrefix = 'slothive-';
const _keyPrefix = '@$slothiveName ';

final _lanePattern = RegExp(r'^slothive-[a-z0-9][a-z0-9-]{0,39}$');

bool isSlothiveUser(String user) => _lanePattern.hasMatch(user);

/// The lanes this build names keep the key their routes were set under.
String slothiveKeyOf(String user) {
  for (final service in SlothiveService.values) {
    if (service.matcher == 'IN-USER,$user') return service.key;
  }
  return '$_keyPrefix${user.substring(slothivePrefix.length)}';
}

String? slothiveMatcherOf(String key) {
  if (!key.startsWith(_keyPrefix)) return null;
  if (SlothiveService.of(key) case final service?) return service.matcher;
  final user = '$slothivePrefix${key.substring(_keyPrefix.length)}';
  return isSlothiveUser(user) ? 'IN-USER,$user' : null;
}

enum SlothiveLaneState { listed, found, gone }

class SlothiveLane {
  const SlothiveLane({
    required this.key,
    required this.name,
    this.state = SlothiveLaneState.listed,
    this.user,
  });

  final String key;
  final String name;
  final SlothiveLaneState state;

  /// None for the desk's entrance, which is matched by its program.
  final String? user;

  Package get package => Package(
    packageName: key,
    label: name,
    system: false,
    internet: true,
    lastUpdateTime: 0,
  );
}

typedef SlothiveReply = ({bool on, Map<String, String> lanes});

const _maxLanes = 64;
const _maxName = 40;

/// Null when [json] is not the desk's answer; an unsound lane is dropped.
SlothiveReply? parseSlothiveReply(Object? json) {
  if (json is! Map || json['kind'] != 'slothive-lanes') return null;
  final list = json['lanes'];
  if (list is! List) return null;
  final lanes = <String, String>{};
  for (final item in list.take(_maxLanes)) {
    if (item is! Map) continue;
    final user = item['user'];
    final name = item['name'];
    if (user is! String || !isSlothiveUser(user)) continue;
    final label = name is String ? name.trim() : '';
    lanes[user] = label.isEmpty || label.length > _maxName
        ? user.substring(slothivePrefix.length)
        : label;
  }
  return (on: json['on'] != false, lanes: lanes);
}

/// The desk's lanes, or this build's own before it ever answered; then those
/// only seen at work; then the dropped ones, kept for their routes.
List<({String user, String name, SlothiveLaneState state})> mergeSlothiveLanes({
  required Map<String, String> known,
  required List<String>? listed,
  required Set<String> seen,
  required Map<String, String> builtIn,
}) {
  final names = {...builtIn, ...known};
  final current = listed ?? builtIn.keys.toList();
  String nameOf(String user) =>
      names[user] ?? user.substring(slothivePrefix.length);
  final found = [
    for (final user in seen)
      if (!current.contains(user)) user,
  ]..sort();
  final gone = [
    for (final user in known.keys)
      if (!current.contains(user) && !seen.contains(user)) user,
  ];
  return [
    for (final user in current)
      (user: user, name: nameOf(user), state: SlothiveLaneState.listed),
    for (final user in found)
      (user: user, name: nameOf(user), state: SlothiveLaneState.found),
    for (final user in gone)
      (user: user, name: nameOf(user), state: SlothiveLaneState.gone),
  ];
}
