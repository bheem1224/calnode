import { afterEach, expect, test } from 'vitest';
import { cleanup, render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';
import CalendarSelectionList from '$lib/components/CalendarSelectionList.svelte';

afterEach(async () => {
	cleanup(); document.documentElement.classList.remove('dark'); await page.viewport(1280, 720);
});

test.each(['light', 'dark'])('holiday controls preserve conflict toggle and fit mobile in %s', async theme => {
	await page.viewport(320, 844); document.documentElement.classList.toggle('dark', theme === 'dark');
	const { container } = await render(CalendarSelectionList, { props: { provider: 'microsoft', calendars: [
		{ id: 'main', name: 'Calendar', primary: true, writable: true, check_conflicts: true, is_destination: true, is_holiday: false },
		{ id: 'holiday', name: 'United States holidays and observances', primary: false, writable: false, check_conflicts: true, is_destination: false, is_holiday: false }
	] } });
	const holiday = page.getByRole('checkbox', { name: 'Use United States holidays and observances as a holiday calendar', exact: true });
	await holiday.click(); await expect.element(holiday).toBeChecked();
	const check = page.getByRole('checkbox', { name: 'Check United States holidays and observances for conflicts', exact: true });
	await expect.element(check).toBeChecked(); await check.click();
	await expect.element(check).not.toBeChecked(); await expect.element(holiday).toBeChecked();
	await check.click(); await expect.element(check).toBeChecked();
	await expect.element(page.getByRole('checkbox', { name: 'Use Calendar as a holiday calendar', exact: true })).toBeDisabled();
	for (const label of container.querySelectorAll('label')) expect(label.getBoundingClientRect().height).toBeGreaterThanOrEqual(44);
	expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(320);
	await page.screenshot({ path: `./__screenshots__/holiday-calendars-${theme}.png` });
});

test('holiday classification prevents using a writable feed as destination and can be cleared', async () => {
	await render(CalendarSelectionList, { props: { provider: 'google', calendars: [
		{ id: 'feed', name: 'Holiday feed', primary: false, writable: true, check_conflicts: false, is_destination: false, is_holiday: true }
	] } });
	const target = page.getByRole('checkbox', { name: 'Write bookings into Holiday feed (select again to clear)', exact: true });
	await expect.element(target).toBeDisabled();
	await page.getByRole('checkbox', { name: 'Use Holiday feed as a holiday calendar', exact: true }).click();
	await expect.element(target).not.toBeDisabled(); await target.click();
	await expect.element(target).toBeChecked();
});

test('unsupported providers do not offer holiday classification', async () => {
	await render(CalendarSelectionList, { props: { provider: 'caldav', calendars: [
		{ id: 'feed', name: 'Calendar', primary: false, writable: true, check_conflicts: true, is_destination: false }
	] } });
	await expect.element(page.getByRole('checkbox', { name: 'Use Calendar as a holiday calendar', exact: true })).not.toBeInTheDocument();
});
