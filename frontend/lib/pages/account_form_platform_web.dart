class FileSystemException implements Exception {
  const FileSystemException();
}

Map<String, String> get environment => const {};

String get pathSeparator => '/';

bool get isWindows => false;

bool get isMacOS => false;

Never _unsupported() =>
    throw UnsupportedError('Local credential files are unavailable on Web');

String resolveDirectorySymbolicLinksSync(String path) => _unsupported();

String resolveFileSymbolicLinksSync(String path) => _unsupported();

String fileParentPath(String path) => _unsupported();

String readFileAsStringSync(String path) => _unsupported();

bool fileExistsSync(String path) => _unsupported();

void deleteFileSync(String path) => _unsupported();

bool directoryExistsSync(String path) => _unsupported();

Iterable<List<int>> readKimiDesktopBlobs(String path) => _unsupported();
