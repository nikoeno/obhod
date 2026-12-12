import { describe, expect, it } from 'vitest';
import { lastErrors, lastErrorUnknown, subscriptionErrors } from '../../design/copy';
import { lastErrorText, subscriptionErrorText } from './errors';
import { serverErrorText, testResultText } from './serverText';

describe('lastError sentences (docs/UI.md section 10)', () => {
  const expected: Record<string, string> = {
    network: 'Could not reach your provider. Your servers were kept.',
    tls: 'Could not open a secure connection to your provider. Your servers were kept.',
    http_status: 'Your provider refused the request. The subscription may have expired. Your servers were kept.',
    too_large: 'Your provider sent more than this app accepts. Your servers were kept.',
    blocked_address: 'The subscription points to a local or private address, which the app does not allow.',
    encrypted: 'Your provider sent an encrypted list that only Happ can read. Ask for a plain subscription.',
    format: 'Your provider sent a format this app cannot read. Your servers were kept.',
    empty: 'Your provider sent an empty list. Your servers were kept.',
    no_usable: "None of your provider's servers can be used by this app. Your servers were kept.",
  };

  it('has the documented sentence for each of the nine codes', () => {
    for (const [code, text] of Object.entries(expected)) expect(lastErrorText(code)).toBe(text);
    expect(Object.keys(lastErrors).sort()).toEqual(Object.keys(expected).sort());
  });

  it('is empty after a success and generic for a code it does not know', () => {
    expect(lastErrorText('')).toBe('');
    expect(lastErrorText(undefined)).toBe('');
    expect(lastErrorText('brand_new_code')).toBe(lastErrorUnknown);
    expect(lastErrorUnknown).toBe('The last update failed. Your servers were kept.');
  });
});

describe('subscription call errors', () => {
  it('maps every API error code to one fixed sentence', () => {
    const cases: Array<[string, Parameters<typeof subscriptionErrorText>[1], string]> = [
      ['invalid_input', 'add', "Use the subscription's https:// address, without a user name or password."],
      ['subscription_encrypted', 'add', 'This is an encrypted Happ link. Ask your provider for the plain subscription URL.'],
      ['duplicate', 'add', 'This subscription is already in the list.'],
      ['limit_reached', 'add', 'You can add up to 5 subscriptions. Remove one first.'],
      ['busy', 'refresh', 'This subscription is already updating.'],
      ['busy', 'remove', subscriptionErrors.busyRemove],
      ['busy', 'edit', subscriptionErrors.busyAny],
      ['not_found', 'refresh', 'This subscription is no longer in the list.'],
      ['too_large', 'add', subscriptionErrors.too_large],
      ['bad_request', 'add', 'The name must be 1 to 60 characters.'],
      ['bad_request', 'edit', 'The name must be 1 to 60 characters.'],
      ['bad_request', 'refresh', subscriptionErrors.badRequest],
      ['engine_unreachable', 'add', 'The engine is not running.'],
      ['internal', 'add', 'Something went wrong.'],
      ['never_heard_of_it', 'add', 'Something went wrong.'],
    ];
    for (const [code, ctx, text] of cases) expect(subscriptionErrorText({ code, message: 'ignored' }, ctx), `${code}/${ctx}`).toBe(text);
    expect(subscriptionErrorText(null, 'add')).toBe('Something went wrong.');
  });

  it('keeps the too-long sentence apart and never shows any other engine text', () => {
    expect(subscriptionErrorText({ code: 'invalid_input', message: 'The subscription URL is too long.' }, 'add')).toBe('The subscription URL is too long.');
    const leaky = 'bad https://sub.example.com/MARKER-TOKEN';
    for (const code of ['invalid_input', 'duplicate', 'busy', 'not_found', 'bad_request', 'internal', 'odd']) {
      expect(subscriptionErrorText({ code, message: leaky }, 'add')).not.toContain('MARKER-TOKEN');
    }
  });

  it('server calls know the two new codes', () => {
    expect(serverErrorText({ code: 'subscription_managed' }, 'remove')).toBe('This server comes from a subscription. Remove the subscription instead.');
    expect(serverErrorText({ code: 'subscription_encrypted' }, 'add')).toBe('This is an encrypted Happ link. Ask your provider for the plain subscription URL.');
    expect(testResultText({ ok: false, protocol: '', code: 'subscription_encrypted' })).toBe('This is an encrypted Happ link. Ask your provider for the plain subscription URL.');
  });
});
