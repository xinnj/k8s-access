/*
 * Copyright 2025 The Kubernetes Authors
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

import { colorizeLogLine, detectSeverity, filterLogsBySeverity } from './logSeverityFilter';

describe('logSeverityFilter', () => {
  describe('detectSeverity', () => {
    it('detects JSON formats', () => {
      expect(detectSeverity('{"level": "error", "msg": "failed"}')).toBe('error');
      expect(detectSeverity('{"severity":"warning","message":"slow"}')).toBe('warn');
      expect(detectSeverity('{"level":"info","msg":"started"}')).toBe('info');
      expect(detectSeverity('{"level":"debug","msg":"trace"}')).toBe('debug');
      expect(detectSeverity('{"level":"fatal","msg":"died"}')).toBe('error');
    });

    it('detects key-value formats', () => {
      expect(detectSeverity('time="2023-01-01" level=error msg="failed"')).toBe('error');
      expect(detectSeverity('severity=WARNING message="slow"')).toBe('warn');
      expect(detectSeverity('level="info" msg="started"')).toBe('info');
      expect(detectSeverity('level=debug msg="trace"')).toBe('debug');
    });

    it('detects bracketed formats', () => {
      expect(detectSeverity('[ERROR] failed to start')).toBe('error');
      expect(detectSeverity('[WARN] slow response')).toBe('warn');
      expect(detectSeverity('[INFO] app started')).toBe('info');
      expect(detectSeverity('[DEBUG] tracing execution')).toBe('debug');
    });

    it('detects space-delimited formats', () => {
      expect(detectSeverity('2023-01-01 12:00:00 ERROR failed to start')).toBe('error');
      expect(detectSeverity('WARNING slow response')).toBe('warn');
      expect(detectSeverity('INFO app started')).toBe('info');
      expect(detectSeverity('DEBUG tracing execution')).toBe('debug');
      expect(detectSeverity('ERR failed')).toBe('error');
    });

    it('returns null for lines with no detectable severity', () => {
      expect(detectSeverity('Just a normal log line without any keywords')).toBeNull();
      expect(detectSeverity('{"message": "started server on port 8080"}')).toBeNull();
      expect(detectSeverity('Starting up...')).toBeNull();
      // Ensure it does not match partial words
      expect(detectSeverity('information overload')).toBeNull(); // "info" is part of "information" but not word boundary. Wait, \b matches boundary.
      // Actually \binformation\b does not match \binfo\b.
      expect(detectSeverity('ErrorLog is a class')).toBeNull(); // ErrorLog -> errorlog, "error" is not word boundary.
    });
  });

  describe('filterLogsBySeverity', () => {
    const logs = [
      '[ERROR] Database connection failed',
      '[WARN] High memory usage',
      '[INFO] Server started on port 8080',
      '[DEBUG] Initializing plugins',
      'Plain text log without severity',
      '{"level": "error", "message": "Failed to sync"}',
    ];

    it('returns all logs if all severities are selected', () => {
      const result = filterLogsBySeverity(logs, ['error', 'warn', 'info', 'debug']);
      expect(result).toHaveLength(logs.length);
      expect(result).toEqual(logs);
    });

    it('filters logs based on selected severities', () => {
      const result = filterLogsBySeverity(logs, ['error']);
      expect(result).toEqual([
        '[ERROR] Database connection failed',
        'Plain text log without severity',
        '{"level": "error", "message": "Failed to sync"}',
      ]);
    });

    it('always includes logs with no detectable severity', () => {
      const result = filterLogsBySeverity(logs, ['warn', 'debug']);
      expect(result).toContain('Plain text log without severity');
      expect(result).toContain('[WARN] High memory usage');
      expect(result).toContain('[DEBUG] Initializing plugins');
      expect(result).not.toContain('[ERROR] Database connection failed');
      expect(result).not.toContain('[INFO] Server started on port 8080');
      expect(result).not.toContain('{"level": "error", "message": "Failed to sync"}');
    });

    it('returns only structureless logs if no severities are selected', () => {
      const result = filterLogsBySeverity(logs, []);
      expect(result).toEqual(['Plain text log without severity']);
    });
  });
});


describe('colorizeLogLine', () => {
  it('colors the first token and still colors a level after it', () => {
    expect(colorizeLogLine('2023-01-01T12:00:00Z ERROR failed to start')).toBe(
      '\x1b[36m2023-01-01T12:00:00Z\x1b[0m \x1b[31mERROR\x1b[0m failed to start'
    );
  });

  it('colors bracketed, key-value and JSON levels', () => {
    expect(colorizeLogLine('[WARN] slow response')).toBe('[\x1b[33mWARN\x1b[0m] slow response');
    expect(colorizeLogLine('level=info started')).toBe('level=\x1b[34minfo\x1b[0m started');
    expect(colorizeLogLine('{"level":"debug","msg":"x"}')).toBe(
      '{"level":"\x1b[90mdebug\x1b[0m","msg":"x"}'
    );
    expect(colorizeLogLine('{"level": "warn", "msg": "x"}')).toBe(
      '{"level": "\x1b[33mwarn\x1b[0m", "msg": "x"}'
    );
  });

  it('uses the level color when the first token is itself a level', () => {
    expect(colorizeLogLine('INFO server started')).toBe('\x1b[34mINFO\x1b[0m server started');
    expect(colorizeLogLine('ERROR failed')).toBe('\x1b[31mERROR\x1b[0m failed');
  });

  it('marks the first token on plain and workload-prefixed lines', () => {
    expect(colorizeLogLine('GET /healthz 200 3ms')).toBe(
      '\x1b[36mGET\x1b[0m /healthz 200 3ms'
    );
    expect(colorizeLogLine('plain error message')).toBe('\x1b[36mplain\x1b[0m error message');
    expect(colorizeLogLine('[checkout-7bc9d] INFO started worker')).toBe(
      '\x1b[36m[checkout-7bc9d]\x1b[0m \x1b[34mINFO\x1b[0m started worker'
    );
    expect(colorizeLogLine('[checkout-7bc9d] 2023-01-01T12:00:00Z WARN slow')).toBe(
      '\x1b[36m[checkout-7bc9d]\x1b[0m 2023-01-01T12:00:00Z \x1b[33mWARN\x1b[0m slow'
    );
  });

  it('accepts a custom first-token color for workload pod prefixes', () => {
    expect(colorizeLogLine('[pod-a] INFO started', '\x1b[35m')).toBe(
      '\x1b[35m[pod-a]\x1b[0m \x1b[34mINFO\x1b[0m started'
    );
    expect(colorizeLogLine('[pod-a] 2023-01-01T12:00:00Z WARN slow', '\x1b[32m')).toBe(
      '\x1b[32m[pod-a]\x1b[0m 2023-01-01T12:00:00Z \x1b[33mWARN\x1b[0m slow'
    );
  });

  it('leaves existing ANSI output untouched', () => {
    const colored = '\x1b[34m{"level":"error"}\x1b[0m';
    expect(colorizeLogLine(colored)).toBe(colored);
  });
});
