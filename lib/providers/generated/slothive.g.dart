// GENERATED CODE - DO NOT MODIFY BY HAND

part of '../slothive.dart';

// **************************************************************************
// RiverpodGenerator
// **************************************************************************

// GENERATED CODE - DO NOT MODIFY BY HAND
// ignore_for_file: type=lint, type=warning

@ProviderFor(slothiveSeen)
final slothiveSeenProvider = SlothiveSeenProvider._();

final class SlothiveSeenProvider
    extends $FunctionalProvider<Set<String>, Set<String>, Set<String>>
    with $Provider<Set<String>> {
  SlothiveSeenProvider._()
    : super(
        from: null,
        argument: null,
        retry: null,
        name: r'slothiveSeenProvider',
        isAutoDispose: true,
        dependencies: null,
        $allTransitiveDependencies: null,
      );

  @override
  String debugGetCreateSourceHash() => _$slothiveSeenHash();

  @$internal
  @override
  $ProviderElement<Set<String>> $createElement($ProviderPointer pointer) =>
      $ProviderElement(pointer);

  @override
  Set<String> create(Ref ref) {
    return slothiveSeen(ref);
  }

  /// {@macro riverpod.override_with_value}
  Override overrideWithValue(Set<String> value) {
    return $ProviderOverride(
      origin: this,
      providerOverride: $SyncValueProvider<Set<String>>(value),
    );
  }
}

String _$slothiveSeenHash() => r'fc8863e44768e3edd6324c266f6f6d16d42f538a';

/// Asks the desk now and then and takes in lanes seen at work; a silent desk
/// leaves what was known as it was.

@ProviderFor(SlothiveDesk)
final slothiveDeskProvider = SlothiveDeskProvider._();

/// Asks the desk now and then and takes in lanes seen at work; a silent desk
/// leaves what was known as it was.
final class SlothiveDeskProvider extends $NotifierProvider<SlothiveDesk, void> {
  /// Asks the desk now and then and takes in lanes seen at work; a silent desk
  /// leaves what was known as it was.
  SlothiveDeskProvider._()
    : super(
        from: null,
        argument: null,
        retry: null,
        name: r'slothiveDeskProvider',
        isAutoDispose: false,
        dependencies: null,
        $allTransitiveDependencies: null,
      );

  @override
  String debugGetCreateSourceHash() => _$slothiveDeskHash();

  @$internal
  @override
  SlothiveDesk create() => SlothiveDesk();

  /// {@macro riverpod.override_with_value}
  Override overrideWithValue(void value) {
    return $ProviderOverride(
      origin: this,
      providerOverride: $SyncValueProvider<void>(value),
    );
  }
}

String _$slothiveDeskHash() => r'5cbe30b4fd3d1560147276e14eec15750c1ffddb';

/// Asks the desk now and then and takes in lanes seen at work; a silent desk
/// leaves what was known as it was.

abstract class _$SlothiveDesk extends $Notifier<void> {
  void build();
  @$mustCallSuper
  @override
  WhenComplete runBuild() {
    final ref = this.ref as $Ref<void, void>;
    final element =
        ref.element
            as $ClassProviderElement<
              AnyNotifier<void, void>,
              void,
              Object?,
              Object?
            >;
    return element.handleCreate(ref, build);
  }
}

@ProviderFor(slothiveLanes)
final slothiveLanesProvider = SlothiveLanesProvider._();

final class SlothiveLanesProvider
    extends
        $FunctionalProvider<
          List<SlothiveLane>,
          List<SlothiveLane>,
          List<SlothiveLane>
        >
    with $Provider<List<SlothiveLane>> {
  SlothiveLanesProvider._()
    : super(
        from: null,
        argument: null,
        retry: null,
        name: r'slothiveLanesProvider',
        isAutoDispose: true,
        dependencies: null,
        $allTransitiveDependencies: null,
      );

  @override
  String debugGetCreateSourceHash() => _$slothiveLanesHash();

  @$internal
  @override
  $ProviderElement<List<SlothiveLane>> $createElement(
    $ProviderPointer pointer,
  ) => $ProviderElement(pointer);

  @override
  List<SlothiveLane> create(Ref ref) {
    return slothiveLanes(ref);
  }

  /// {@macro riverpod.override_with_value}
  Override overrideWithValue(List<SlothiveLane> value) {
    return $ProviderOverride(
      origin: this,
      providerOverride: $SyncValueProvider<List<SlothiveLane>>(value),
    );
  }
}

String _$slothiveLanesHash() => r'e2deda931f094bd5aa5481f9edc0c1ef492ff062';
